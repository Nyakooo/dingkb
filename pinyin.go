package main

import (
	"database/sql"
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

var pinyinQueryArgs = pinyin.Args{
	Style:     pinyin.Normal,
	Heteronym: true,
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

// nameToken 表示名称中单个字符在拼音/混合搜索下可匹配的候选串。
type nameToken struct {
	raw     string   // 原始小写字符
	pinyins []string // 若为汉字，保存去重后的无声调拼音读音（含多音字）
}

func tokenizeForPinyin(name string) []nameToken {
	tokens := make([]nameToken, 0, len(name))
	for _, r := range name {
		if unicode.IsSpace(r) {
			continue
		}
		tok := nameToken{raw: string(unicode.ToLower(r))}
		if unicode.Is(unicode.Han, r) {
			readings := pinyin.SinglePinyin(r, pinyinQueryArgs)
			if len(readings) > 0 {
				seen := make(map[string]struct{}, len(readings))
				for _, py := range readings {
					py = strings.ToLower(strings.TrimSpace(py))
					if py == "" {
						continue
					}
					if _, ok := seen[py]; ok {
						continue
					}
					seen[py] = struct{}{}
					tok.pinyins = append(tok.pinyins, py)
				}
			}
		}
		tokens = append(tokens, tok)
	}
	return tokens
}

// matchesNameQuery 判断会话名/群名/人名是否匹配查询词：
// 支持忽略大小写的原文子串匹配，以及全拼、首字母、拼音前缀、多音字与中拼混输（如 "zhAngsan"、"zs"、"zhang三"）。
func matchesNameQuery(name, query string) bool {
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return true
	}
	nameLower := strings.ToLower(name)
	if strings.Contains(nameLower, qLower) {
		return true
	}
	qCompact := strings.Join(strings.Fields(qLower), "")
	if qCompact == "" {
		return true
	}
	if qCompact != qLower && strings.Contains(strings.Join(strings.Fields(nameLower), ""), qCompact) {
		return true
	}
	if !hasASCIILetter(qCompact) {
		return false
	}

	tokens := tokenizeForPinyin(name)
	if len(tokens) == 0 {
		return false
	}
	qLen := len(qCompact)
	for start := 0; start < len(tokens); start++ {
		// 使用小规模记忆化搜索，避免多音字导致指数回溯。
		visited := make(map[int]bool)
		var matchFrom func(ti, qi int) bool
		matchFrom = func(ti, qi int) bool {
			if qi == qLen {
				return true
			}
			if ti >= len(tokens) {
				return false
			}
			state := ti*(qLen+1) + qi
			if visited[state] {
				return false
			}
			visited[state] = true

			rem := qCompact[qi:]
			tok := tokens[ti]

			// 1. 直接匹配原字符（支持中英数混输，如 "zhang三"、"h5"）。
			if strings.HasPrefix(rem, tok.raw) {
				if matchFrom(ti+1, qi+len(tok.raw)) {
					return true
				}
			}
			// 2. 匹配汉字拼音：支持全拼、首字母，以及查询词末尾的拼音前缀（如 "zhangs" 匹配 "张三"）。
			for _, py := range tok.pinyins {
				if strings.HasPrefix(rem, py) {
					if matchFrom(ti+1, qi+len(py)) {
						return true
					}
				}
				if len(py) > 0 && rem[0] == py[0] {
					if matchFrom(ti+1, qi+1) {
						return true
					}
				}
				if len(rem) < len(py) && strings.HasPrefix(py, rem) {
					return true
				}
			}
			return false
		}
		if matchFrom(start, 0) {
			return true
		}
	}
	return false
}

func matchedConversationIDs(db *sql.DB, q string) ([]string, error) {
	rows, err := db.Query(`SELECT id,name FROM conversations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, name string
		if err = rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if matchesNameQuery(name, q) {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func matchedSenderNames(db *sql.DB, q string) ([]string, error) {
	if !hasASCIILetter(q) {
		return nil, nil
	}
	rows, err := db.Query(`SELECT DISTINCT sender FROM messages WHERE sender<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var senders []string
	for rows.Next() {
		var s string
		if err = rows.Scan(&s); err != nil {
			return nil, err
		}
		if matchesNameQuery(s, q) {
			senders = append(senders, s)
		}
	}
	return senders, rows.Err()
}

func buildSenderMatchClause(col, pattern string, senders []string) (string, []any) {
	if len(senders) == 0 {
		return col + ` LIKE ? ESCAPE '\'`, []any{pattern}
	}
	placeholders := make([]string, len(senders))
	args := make([]any, 0, len(senders)+1)
	args = append(args, pattern)
	for i, s := range senders {
		placeholders[i] = "?"
		args = append(args, s)
	}
	return `(` + col + ` LIKE ? ESCAPE '\' OR ` + col + ` IN (` + strings.Join(placeholders, ",") + `))`, args
}
