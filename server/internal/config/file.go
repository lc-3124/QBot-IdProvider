package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// loadConfigFile 解析 CONFIG_FILE 指向的 KEY=VALUE 文件。
// 支持：注释行（#）、空行、可选的 export 前缀、单/双引号包裹的值。
func loadConfigFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开 CONFIG_FILE 失败: %w", err)
	}
	defer f.Close()

	out := make(map[string]string)
	sc := bufio.NewScanner(f)
	// 单行配置可能较长（如带参数的 DSN），放宽到 1MB。
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("CONFIG_FILE 第 %d 行格式无效（需要 KEY=VALUE）", lineNo)
		}
		key := strings.TrimSpace(line[:eq])
		if key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("CONFIG_FILE 第 %d 行键名无效: %q", lineNo, key)
		}
		out[key] = parseEnvValue(line[eq+1:])
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读取 CONFIG_FILE 失败: %w", err)
	}
	return out, nil
}

// parseEnvValue 处理引号与行尾注释。
func parseEnvValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw[0] == '"' || raw[0] == '\'' {
		quote := raw[0]
		var b strings.Builder
		closed := false
		for i := 1; i < len(raw); i++ {
			c := raw[i]
			if quote == '"' && c == '\\' && i+1 < len(raw) {
				i++
				switch raw[i] {
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte(raw[i])
				}
				continue
			}
			if c == quote {
				closed = true
				break
			}
			b.WriteByte(c)
		}
		val := b.String()
		if closed && quote == '"' {
			// 回退到标准转义处理以兼容 \uXXXX 等写法；失败时保留手工解析结果。
			if unq, err := strconv.Unquote(raw[:lenValToQuote(raw)]); err == nil {
				return unq
			}
		}
		return val
	}
	// 未加引号：只剥离「空白 + #」形式的行尾注释，避免误伤值里的 #。
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && (i == 0 || raw[i-1] == ' ' || raw[i-1] == '\t') {
			return strings.TrimSpace(raw[:i])
		}
	}
	return raw
}

// lenValToQuote 返回 raw 中从开头到闭合双引号（含）的长度，找不到时返回 len(raw)。
func lenValToQuote(raw string) int {
	for i := 1; i < len(raw); i++ {
		if raw[i] == '\\' {
			i++
			continue
		}
		if raw[i] == '"' {
			return i + 1
		}
	}
	return len(raw)
}
