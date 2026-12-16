package services

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Keep source offsets rather than serializing a parsed configuration. Comments,
// whitespace, quoted values and blocks outside a change remain byte-for-byte.
type directive struct {
	words      []string
	children   []*directive
	start, end int
	block      bool
	raw        string
	role       string
}

var errStructure = errors.New("无法识别 Nginx 配置结构，请检查引号、分号和花括号")

func parseNginx(src string) (*directive, error) {
	root := &directive{block: true, end: len(src), raw: src}
	stack := []*directive{root}
	var words []string
	start := 0
	for i := 0; i < len(src); {
		parent := stack[len(stack)-1]
		switch src[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case '}':
			if len(words) > 0 || len(stack) == 1 {
				return nil, errStructure
			}
			i++
			parent.end = i
			parent.raw = src[parent.start:i]
			stack = stack[:len(stack)-1]
		case '{', ';':
			if len(words) == 0 || len(stack) > 64 {
				return nil, errStructure
			}
			d := &directive{start: start, end: i + 1, words: words, raw: src[start : i+1], block: src[i] == '{'}
			parent.children = append(parent.children, d)
			if d.block {
				stack = append(stack, d)
			}
			words = nil
			i++
		default:
			token := i
			if len(words) == 0 {
				start = i
			}
			var quote byte
			for i < len(src) {
				ch := src[i]
				if ch == '\\' {
					i += 2
					continue
				}
				if quote != 0 {
					if ch == quote {
						quote = 0
					}
				} else if ch == '"' || ch == '\'' {
					quote = ch
				} else if ch == '{' && i > token && src[i-1] == '$' {
					j := strings.IndexByte(src[i:], '}')
					if j < 0 {
						return nil, errStructure
					}
					i += j
				} else if strings.IndexByte(" \t\r\n;{}", ch) >= 0 {
					break
				}
				i++
			}
			if quote != 0 || i > len(src) {
				return nil, errStructure
			}
			words = append(words, src[token:i])
		}
	}
	if len(words) != 0 || len(stack) != 1 {
		return nil, errStructure
	}
	return root, nil
}

func (d *directive) key() string {
	if d.role != "" {
		return d.role
	}
	if d.block {
		return strings.Join(d.words, " ")
	}
	if len(d.words) > 1 {
		switch d.words[0] {
		case "proxy_set_header":
			return "proxy_set_header " + strings.ToLower(d.words[1])
		case "listen":
			if strings.HasPrefix(d.words[1], "[::]:") {
				return "listen IPv6"
			}
		}
	}
	return d.words[0]
}

func (d *directive) find(key string) (*directive, error) {
	var match *directive
	for _, item := range d.children {
		if item.key() != key {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("配置中有多个 %s，无法唯一定位，请在配置文件中调整", key)
		}
		match = item
	}
	return match, nil
}

func (d *directive) value(key string) string {
	if d == nil {
		return ""
	}
	item, err := d.find(key)
	if err != nil || item == nil || item.block {
		return ""
	}
	offset := 1
	if item.words[0] == "proxy_set_header" {
		offset = 2
	}
	return strings.Join(item.words[offset:], " ")
}

type textChange struct {
	start, end int
	text       string
}

func applyText(src string, changes []textChange) (string, error) {
	slices.SortStableFunc(changes, func(a, b textChange) int {
		if a.start == b.start {
			return a.end - b.end
		}
		return a.start - b.start
	})
	var b strings.Builder
	cursor := 0
	for _, c := range changes {
		if c.start < cursor || c.end < c.start || c.end > len(src) {
			return "", errStructure
		}
		b.WriteString(src[cursor:c.start])
		b.WriteString(c.text)
		cursor = c.end
	}
	b.WriteString(src[cursor:])
	if b.Len() > maxConfigSize {
		return "", errors.New("合并后配置超过 128 KiB")
	}
	return b.String(), nil
}

func insertion(src string, parent *directive, text string, depth int) textChange {
	// New top-level maps must precede servers which reference their variables.
	if depth == 0 {
		return textChange{0, 0, text + "\n"}
	}
	pos := parent.end - 1
	line := strings.LastIndexByte(src[:pos], '\n') + 1
	indent := strings.Repeat("    ", depth)
	if strings.TrimSpace(src[line:pos]) == "" {
		return textChange{line, line, indent + text + "\n"}
	}
	return textChange{pos, pos, "\n" + indent + text + "\n" + strings.Repeat("    ", depth-1)}
}
