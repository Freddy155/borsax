package mubasher

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	JSONVersion   = "DFN_JSON_3.0"
	ClientVersion = "11.2221.0.15"
	ChannelID     = 33
	LanguageID    = "EN"
)

type pair struct {
	k string
	v any
}

func mixBlock(fields []pair) string {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, `"`+f.k+`": `+mixValue(f.v))
	}
	return strings.Join(parts, ", ")
}

func mixValue(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "null"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func BuildLoginRequest(username, password, clientIP string) string {
	if clientIP == "" {
		clientIP = "0.0.0.0"
	}
	header := []pair{
		{"VER", JSONVersion},
		{"CL_VER", ClientVersion},
		{"CHNL_ID", ChannelID},
		{"MSG_GRP", 5},
		{"MSG_TYP", 1},
		{"LANG_ID", LanguageID},
		{"COMPRSSN", 1},
		{"CL_IP", clientIP},
	}
	body := []pair{
		{"LGN_NME", username},
		{"PWD", MD5Hex(password)},
		{"PWD_NEW", PBKDF2Hex(password)},
	}
	return `{"HED": {` + mixBlock(header) + `}, "DAT": {` + mixBlock(body) + "}}\n"
}

type MixMessage struct {
	Header map[string]any
	Body   map[string]any
}

func ParseMixResponse(raw string) (MixMessage, error) {
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return MixMessage{}, err
	}
	header := flattenHeader(data["HED"])
	body, _ := data["DAT"].(map[string]any)
	if asInt(header["COMPRSSN"]) == 1 {
		if compressed, _ := body["COMPRESSED_MSG"].(string); compressed != "" {
			inflated, err := unzipB64(compressed)
			if err != nil {
				return MixMessage{}, err
			}
			if err := json.Unmarshal(inflated, &data); err != nil {
				return MixMessage{}, err
			}
			header = flattenHeader(data["HED"])
			body, _ = data["DAT"].(map[string]any)
		}
	}
	flat := map[string]any{}
	for k, v := range body {
		key := strings.Trim(k, `"`)
		if child, ok := v.(map[string]any); ok {
			flat[key] = flattenMap(child)
		} else {
			flat[key] = unwrap(v)
		}
	}
	return MixMessage{Header: header, Body: flat}, nil
}

func flattenHeader(v any) map[string]any {
	src, _ := v.(map[string]any)
	out := map[string]any{}
	for k, val := range src {
		out[strings.Trim(k, `"`)] = unwrap(val)
	}
	return out
}

func flattenMap(src map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range src {
		out[strings.Trim(k, `"`)] = unwrap(v)
	}
	return out
}

func unwrap(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var inner any
		if json.Unmarshal([]byte(s), &inner) == nil {
			return inner
		}
		return strings.Trim(s, `"`)
	}
	return s
}

func unzipB64(compressed string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(compressed)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case string:
		i, err := strconv.Atoi(strings.Trim(n, `"`))
		if err != nil {
			return 0
		}
		return i
	default:
		return 0
	}
}

func asString(v any) string {
	switch n := v.(type) {
	case string:
		return n
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case nil:
		return ""
	default:
		return fmt.Sprint(n)
	}
}

func PipeHeader(dat map[string]any, key string) []string {
	hed, _ := dat["HED"].(map[string]any)
	if hed == nil {
		return nil
	}
	raw := hed[key]
	if list, ok := raw.([]any); ok && len(list) > 0 {
		raw = list[0]
	}
	s := asString(raw)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func PipeRows(dat map[string]any, key string) []string {
	body, _ := dat["DAT"].(map[string]any)
	if body == nil {
		return nil
	}
	if rows := pipeList(body, key); len(rows) > 0 {
		return rows
	}
	// The live master puts the tables on DAT.SRC[0], not DAT itself.
	src, _ := body["SRC"].([]any)
	if len(src) == 0 {
		return nil
	}
	inner, _ := src[0].(map[string]any)
	return pipeList(inner, key)
}

func pipeList(body map[string]any, key string) []string {
	if body == nil {
		return nil
	}
	switch rows := body[key].(type) {
	case string:
		return []string{rows}
	case []any:
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, asString(row))
		}
		return out
	default:
		return nil
	}
}

func ZipPipeRow(header []string, row string) map[string]string {
	parts := strings.Split(row, "|")
	n := len(header)
	if len(parts) < n {
		n = len(parts)
	}
	out := make(map[string]string, n)
	for i := 0; i < n; i++ {
		out[header[i]] = parts[i]
	}
	return out
}
