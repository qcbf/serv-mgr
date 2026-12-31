package services

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"serv-mgr/internal/hostcmd"
	"serv-mgr/internal/httpx"
)

const socket = "/var/run/docker.sock"

// The caller never chooses a Docker endpoint or supplies an arbitrary API body.
// Do not follow redirects or consult HTTP_PROXY with a privileged socket.
var dockerClient = &http.Client{
	Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
		},
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type engine struct {
	ctx  context.Context
	base string
}

type engineError struct {
	status  int
	message string
}

func (e *engineError) Error() string { return e.message }

func (d engine) request(method, route string, body any, into any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(d.ctx, method, "http://docker"+d.base+route, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := dockerClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var msg struct{ Message string }
		if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&msg); err != nil || msg.Message == "" {
			msg.Message = "Docker 返回 " + res.Status
		}
		return &engineError{status: res.StatusCode, message: msg.Message}
	}
	switch v := into.(type) {
	case nil:
		return nil
	case func(io.Reader) error:
		return v(res.Body)
	default:
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(into)
	}
}

var (
	apiVersion   = regexp.MustCompile(`^1\.[0-9]{1,3}$`)
	idPattern    = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	namePattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
	imagePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9.-]*(:[0-9]{1,5})?/)?([a-z0-9][a-z0-9_.-]*/)*[a-z0-9][a-z0-9_.-]*(:[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127})?$`)
	envPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	portPattern  = regexp.MustCompile(`^([1-9][0-9]{0,4}):([1-9][0-9]{0,4})(?:/(tcp|udp))?$`)
)

func connect(ctx context.Context) (engine, status) {
	d := engine{ctx: ctx}
	s := status{Installable: canInstall()}
	if !linux {
		return d, s
	}
	_, err := os.Stat(socket)
	s.Installed = installed("dockerd") || installed("docker") || err == nil
	if !s.Installed {
		return d, s
	}
	var info struct{ ApiVersion, Version string }
	if err := d.request("GET", "/version", nil, &info); err != nil {
		s.Issue = "本地 Docker 引擎未响应。请检查服务与套接字权限。 " + err.Error()
		return d, s
	}
	if !apiVersion.MatchString(info.ApiVersion) {
		s.Issue = "不支持的 Docker API 版本"
		return d, s
	}
	d.base = "/v" + info.ApiVersion
	s.Running, s.Version = true, info.Version
	return d, s
}

// Keep only display fields. Docker's raw responses may contain environment
// values, driver secrets and labels that have no place in a listing.
type containerInfo struct {
	Id, State, Status, Image string
	Names                    []string
	Ports                    []struct {
		IP, Type                string
		PrivatePort, PublicPort int
	}
}
type imageInfo struct {
	Id            string
	RepoTags      []string
	Size, Created int64
}
type volumeInfo struct{ Name, Driver, CreatedAt string }
type networkInfo struct {
	Id, Name, Driver, Scope string
	IPAM                    struct {
		Config []struct{ Subnet, Gateway string }
	}
}

func dockerList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	d, s := connect(ctx)
	var items any
	var err error
	if s.Running {
		switch r.PathValue("section") {
		case "containers":
			items = &[]containerInfo{}
			err = d.request("GET", "/containers/json?all=1", nil, items)
		case "images":
			items = &[]imageInfo{}
			err = d.request("GET", "/images/json", nil, items)
		case "volumes":
			var result struct{ Volumes []volumeInfo }
			err = d.request("GET", "/volumes", nil, &result)
			items = result.Volumes
		case "networks":
			items = &[]networkInfo{}
			err = d.request("GET", "/networks", nil, items)
		case "logs":
			id := r.URL.Query().Get("id")
			if !idPattern.MatchString(id) {
				err = errors.New("容器 ID 无效")
				break
			}
			params, e := dockerLogParams(r.URL.Query())
			if e != nil {
				err = e
				break
			}
			err = d.request("GET", "/containers/"+id+"/logs?"+params, nil, func(body io.Reader) error {
				var e error
				items, e = logText(body)
				return e
			})
		default:
			httpx.Error(w, 404, "未知的 Docker 资源")
			return
		}
	}
	if err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	httpx.JSON(w, map[string]any{"status": s, "items": items})
}

func dockerLogParams(q url.Values) (string, error) {
	n, err := logLines(q.Get("tail"))
	if err != nil {
		return "", err
	}
	values := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(n)}, "timestamps": {"1"}}
	switch q.Get("stream") {
	case "", "both":
	case "stderr":
		values.Set("stdout", "0")
	case "stdout":
		values.Set("stderr", "0")
	default:
		return "", errors.New("日志输出类型无效")
	}
	if q.Get("timestamps") == "0" {
		values.Set("timestamps", "0")
	}
	return values.Encode(), nil
}

// TTY logs are plain bytes. Other containers use Docker's 8-byte multiplex header.
func logText(body io.Reader) (string, error) {
	const limit = 128 << 10
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	tail := ""
	if len(data) > limit {
		data = data[:limit]
		tail = "\n… 日志已截断"
	}
	if len(data) < 8 || data[0] > 2 || data[1] != 0 || data[2] != 0 || data[3] != 0 {
		return string(data) + tail, nil
	}
	var b strings.Builder
	for len(data) >= 8 {
		n := int(binary.BigEndian.Uint32(data[4:8]))
		data = data[8:]
		if n > len(data) {
			n = len(data)
		}
		b.Write(data[:n])
		data = data[n:]
	}
	return b.String() + tail, nil
}

type dockerInput struct {
	Op, ID, Name, Image, Restart, Ports, Env, Mounts, Network string
	Public, PullMissing                                       bool
	MemoryMB                                                  int64
}

func (a dockerInput) config() (map[string]any, error) {
	if !namePattern.MatchString(a.Name) || len(a.Name) < 2 {
		return nil, errors.New("容器名至少两个字符，以字母或数字开头，可含下划线、点和连字符")
	}
	if !imagePattern.MatchString(a.Image) {
		return nil, errors.New("请输入镜像名，如 nginx:alpine 或 ghcr.io/用户/镜像:标签")
	}
	switch a.Restart {
	case "no", "always", "on-failure", "unless-stopped":
	default:
		return nil, errors.New("重启策略无效")
	}
	if a.MemoryMB < 0 || a.MemoryMB >= 1<<43 {
		return nil, errors.New("内存大小无效，填 0 表示不限")
	}
	if a.Network == "" {
		a.Network = "bridge"
	}
	if !namePattern.MatchString(a.Network) {
		return nil, errors.New("网络名称无效")
	}
	if (a.Network == "host" || a.Network == "none") && strings.TrimSpace(a.Ports) != "" {
		return nil, errors.New("主机网络和无网络模式不支持端口映射")
	}
	ip := "127.0.0.1"
	if a.Public {
		ip = "0.0.0.0"
	}
	exposed := map[string]struct{}{}
	bindings := map[string][]map[string]string{}
	used := map[string]bool{}
	for _, pair := range strings.Fields(a.Ports) {
		m := portPattern.FindStringSubmatch(pair)
		if m == nil {
			return nil, errors.New("端口格式应为 主机端口:容器端口，协议可选 /tcp 或 /udp")
		}
		host, _ := strconv.Atoi(m[1])
		target, _ := strconv.Atoi(m[2])
		if host > 65535 || target > 65535 {
			return nil, errors.New("端口超出范围")
		}
		if m[3] == "" {
			m[3] = "tcp"
		}
		addr := m[1] + "/" + m[3]
		if used[addr] {
			return nil, fmt.Errorf("主机端口 %s 重复，请为不同服务指定不同端口", addr)
		}
		used[addr] = true
		key := m[2] + "/" + m[3]
		exposed[key] = struct{}{}
		bindings[key] = append(bindings[key], map[string]string{"HostIp": ip, "HostPort": m[1]})
	}
	mounts := strings.Fields(a.Mounts)
	for _, mount := range mounts {
		src, dst, _ := strings.Cut(strings.TrimSuffix(mount, ":ro"), ":")
		validPath := func(p string) bool {
			return path.IsAbs(p) && path.Clean(p) == p && p != "/" && !strings.ContainsAny(p, ":\x00")
		}
		if !(namePattern.MatchString(src) || validPath(src)) || !validPath(dst) {
			return nil, errors.New("请填写 卷名:/容器路径 或 /主机路径:/容器路径，可加 :ro 只读")
		}
	}
	env := []string{}
	for _, line := range strings.Split(a.Env, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if !envPattern.MatchString(line) || strings.ContainsRune(line, 0) {
			return nil, errors.New("环境变量应每行填写一个 KEY=VALUE")
		}
		env = append(env, line)
	}
	return map[string]any{
		"Image": a.Image, "Env": env, "ExposedPorts": exposed,
		"HostConfig": map[string]any{
			"Memory":        a.MemoryMB << 20,
			"PortBindings":  bindings,
			"Binds":         mounts,
			"NetworkMode":   a.Network,
			"RestartPolicy": map[string]string{"Name": a.Restart},
		},
	}, nil
}

func (d engine) change(a dockerInput) error {
	switch a.Op {
	case "start", "restart", "stop", "pause", "unpause", "remove":
		if !idPattern.MatchString(a.ID) {
			return errors.New("容器 ID 无效")
		}
		route := "/containers/" + a.ID
		if a.Op == "remove" {
			return d.request("DELETE", route, nil, nil)
		}
		return d.request("POST", route+"/"+a.Op, nil, nil)
	case "create":
		config, err := a.config()
		if err != nil {
			return err
		}
		if a.PullMissing {
			// Only a missing image warrants a pull. Never retry container creation
			// after ambiguous failures such as a disconnected socket.
			err := d.request("GET", "/images/"+url.PathEscape(a.Image)+"/json", nil, nil)
			if err != nil {
				var response *engineError
				if !errors.As(err, &response) || response.status != http.StatusNotFound {
					return err
				}
				if err := d.change(dockerInput{Op: "pull", Image: a.Image}); err != nil {
					return fmt.Errorf("拉取 %s 失败，%w", a.Image, err)
				}
			}
		}
		var result struct{ Id string }
		if err := d.request("POST", "/containers/create?name="+url.QueryEscape(a.Name), config, &result); err != nil {
			return err
		}
		if !idPattern.MatchString(result.Id) {
			return errors.New("Docker 返回了无效的容器 ID")
		}
		if err := d.request("POST", "/containers/"+result.Id+"/start", nil, nil); err != nil {
			return fmt.Errorf("容器已创建但未启动，请刷新列表。%w", err)
		}
		return nil
	case "pull":
		if !imagePattern.MatchString(a.Image) {
			return errors.New("镜像名无效")
		}
		image, tag := a.Image, "latest"
		if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
			image, tag = image[:i], image[i+1:]
		}
		q := url.Values{"fromImage": {image}, "tag": {tag}}
		return d.request("POST", "/images/create?"+q.Encode(), nil, pullResult)
	case "delete-image":
		id := strings.TrimPrefix(a.ID, "sha256:")
		if !idPattern.MatchString(id) {
			return errors.New("镜像 ID 无效")
		}
		return d.request("DELETE", "/images/"+id, nil, nil)
	case "create-volume", "create-network":
		if !namePattern.MatchString(a.Name) || len(a.Name) < 2 {
			return errors.New("名称至少需要两个字符，仅限英文字母、数字、下划线、点和连字符")
		}
		if a.Op == "create-volume" {
			return d.request("POST", "/volumes/create", map[string]string{"Name": a.Name}, nil)
		}
		return d.request("POST", "/networks/create", map[string]string{"Name": a.Name, "Driver": "bridge"}, nil)
	case "delete-volume":
		if !namePattern.MatchString(a.Name) {
			return errors.New("存储卷名称无效")
		}
		return d.request("DELETE", "/volumes/"+a.Name, nil, nil)
	case "delete-network":
		if !idPattern.MatchString(a.ID) {
			return errors.New("网络 ID 无效")
		}
		return d.request("DELETE", "/networks/"+a.ID, nil, nil)
	default:
		return errors.New("不支持的 Docker 操作")
	}
}

// Docker pull returns HTTP 200 even when a registry error follows in the stream.
func pullResult(body io.Reader) error {
	in := &io.LimitedReader{R: body, N: 8 << 20}
	scanner := bufio.NewScanner(in)
	seen := false
	for scanner.Scan() {
		var event struct{ Error string }
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return err
		}
		if event.Error != "" {
			return errors.New(event.Error)
		}
		seen = true
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !seen || in.N == 0 {
		return errors.New("未能确认拉取结果，请刷新列表")
	}
	return nil
}

func dockerAction(w http.ResponseWriter, r *http.Request) {
	var a dockerInput
	if !httpx.Decode(w, r, &a) {
		return
	}
	switch a.Op {
	case "install":
		finish(w, install(r.Context(), "docker.io", "docker.service"))
	case "start-engine":
		finish(w, hostcmd.Check(r.Context(), time.Minute, "systemctl", "start", "docker.service"))
	default:
		timeout := 45 * time.Second
		if a.Op == "pull" || a.Op == "create" && a.PullMissing {
			timeout = 10 * time.Minute
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		d, s := connect(ctx)
		if !s.Running {
			httpx.Error(w, 409, "Docker 服务不可用")
			return
		}
		finish(w, d.change(a))
	}
}
