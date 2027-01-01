package install

// JSONC 支持：CodeBuddy 等平台的 MCP 配置允许 // 与 /* */ 注释、尾随逗号与 UTF-8 BOM。
// 这里用词法状态机剥离注释与尾随逗号，字符串字面量内（如 "https://..."）原样保留。
// 注释与逗号被替换为空格（换行保留），输出仍是合法 JSON，便于后续 json.Decoder 解析与报错定位。

// stripJSONC 把 JSONC 字节串转换为标准 JSON 字节串（不改动字符串内容）。
func stripJSONC(in []byte) []byte {
	// 去 UTF-8 BOM
	if len(in) >= 3 && in[0] == 0xEF && in[1] == 0xBB && in[2] == 0xBF {
		in = in[3:]
	}
	// 第一遍：剥离注释
	out := make([]byte, 0, len(in))
	const (
		stNormal = iota
		stString
		stStringEsc
		stLineComment
		stBlockComment
	)
	state := stNormal
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch state {
		case stNormal:
			switch {
			case c == '"':
				state = stString
				out = append(out, c)
			case c == '/' && i+1 < len(in) && in[i+1] == '/':
				state = stLineComment
				out = append(out, ' ', ' ')
				i++
			case c == '/' && i+1 < len(in) && in[i+1] == '*':
				state = stBlockComment
				out = append(out, ' ', ' ')
				i++
			default:
				out = append(out, c)
			}
		case stString:
			out = append(out, c)
			if c == '\\' {
				state = stStringEsc
			} else if c == '"' {
				state = stNormal
			}
		case stStringEsc:
			// 转义字符原样保留（包括 \" 与 \\）
			out = append(out, c)
			state = stString
		case stLineComment:
			if c == '\n' {
				out = append(out, '\n')
				state = stNormal
			} else {
				out = append(out, ' ')
			}
		case stBlockComment:
			if c == '*' && i+1 < len(in) && in[i+1] == '/' {
				out = append(out, ' ', ' ')
				i++
				state = stNormal
			} else if c == '\n' {
				out = append(out, '\n')
			} else {
				out = append(out, ' ')
			}
		}
	}
	// 第二遍：去除尾随逗号（对象/数组闭合前的最后一个逗号）
	res := make([]byte, 0, len(out))
	state = stNormal
	for i := 0; i < len(out); i++ {
		c := out[i]
		switch state {
		case stNormal:
			if c == '"' {
				state = stString
				res = append(res, c)
				continue
			}
			if c == ',' {
				j := i + 1
				for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\r' || out[j] == '\n') {
					j++
				}
				if j < len(out) && (out[j] == '}' || out[j] == ']') {
					res = append(res, ' ') // 用空格占位，保持长度与位置
					continue
				}
			}
			res = append(res, c)
		case stString:
			res = append(res, c)
			if c == '\\' {
				state = stStringEsc
			} else if c == '"' {
				state = stNormal
			}
		case stStringEsc:
			res = append(res, c)
			state = stString
		}
	}
	return res
}
