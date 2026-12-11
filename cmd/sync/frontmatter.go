package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
)

var frontMatterLineRe = regexp.MustCompile(`^([A-Za-z0-9_-]+):[ \t]*(.*)$`)

// parseFrontMatter splits an optional leading front matter block from a
// markdown document:
//
//	---
//	title: Reading Streams
//	---
//
// Only flat "key: value" string pairs are supported. A value wrapped in one
// matching pair of double or single quotes loses them, as in YAML (a title
// with a colon must be quoted to be valid YAML on GitHub); inside double
// quotes a backslash-escaped quote is a quote, inside single quotes a
// doubled quote is one. Documents without a leading "---" line pass through
// unchanged with an empty map. The returned body is always a suffix of data.
func parseFrontMatter(data []byte) (map[string]string, []byte, error) {
	meta := map[string]string{}
	if !bytes.HasPrefix(data, []byte("---\n")) && !bytes.HasPrefix(data, []byte("---\r\n")) {
		return meta, data, nil
	}

	offset := bytes.IndexByte(data, '\n') + 1
	for lineNo := 2; ; lineNo++ {
		if offset >= len(data) {
			return nil, nil, fmt.Errorf("front matter is never closed")
		}
		end := bytes.IndexByte(data[offset:], '\n')
		if end < 0 {
			end = len(data) - offset
		}
		line := strings.TrimSuffix(string(data[offset:offset+end]), "\r")
		offset += end + 1

		if line == "---" {
			if offset > len(data) {
				offset = len(data)
			}
			return meta, data[offset:], nil
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := frontMatterLineRe.FindStringSubmatch(line)
		if m == nil {
			return nil, nil, fmt.Errorf("front matter line %d is not \"key: value\": %q", lineNo, line)
		}
		meta[m[1]] = unquote(strings.TrimSpace(m[2]))
	}
}

// unquote strips one matching pair of surrounding quotes from v and
// resolves the quote escape of that style. Anything else is returned as is.
func unquote(v string) string {
	if len(v) < 2 || v[0] != v[len(v)-1] {
		return v
	}
	switch v[0] {
	case '"':
		return strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
	case '\'':
		return strings.ReplaceAll(v[1:len(v)-1], `''`, `'`)
	}
	return v
}
