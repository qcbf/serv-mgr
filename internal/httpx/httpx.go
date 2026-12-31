// Package httpx contains the small set of primitives shared by authenticated handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

func JSON(w http.ResponseWriter, value any) {
	writeJSON(w, http.StatusOK, value)
}

func Error(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		Error(w, 415, "需要 JSON 格式")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	err := dec.Decode(value)
	if err == nil {
		if err = dec.Decode(new(any)); err == io.EOF {
			return true
		}
		if err == nil {
			Error(w, 400, "只允许提交一个 JSON 对象")
			return false
		}
	}
	var tooLarge *http.MaxBytesError
	var syntax *json.SyntaxError
	var mismatch *json.UnmarshalTypeError
	switch {
	case errors.As(err, &tooLarge):
		Error(w, 413, "JSON 请求体超过 2 MiB 上限")
	case errors.Is(err, io.EOF):
		Error(w, 400, "请求体为空，需要 JSON 数据")
	case errors.Is(err, io.ErrUnexpectedEOF):
		Error(w, 400, "JSON 数据不完整，请检查网络连接或重新提交")
	case errors.As(err, &syntax):
		Error(w, 400, fmt.Sprintf("JSON 在第 %d 字节附近有语法错误", syntax.Offset))
	case errors.As(err, &mismatch):
		Error(w, 400, fmt.Sprintf("JSON 字段 %q 类型错误，收到 %s，需要 %s", mismatch.Field, mismatch.Value, mismatch.Type))
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		Error(w, 400, fmt.Sprintf("请求含不支持的字段 %.100s，请刷新页面检查版本", strings.TrimPrefix(err.Error(), "json: unknown field ")))
	default:
		Error(w, 400, "读取 JSON 请求失败，请检查连接和请求格式")
	}
	return false
}
