package host

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Keep browser hints and authoritative server checks on the same word list.
//
//go:embed username_policy.json
var usernamePolicyJSON []byte

type usernameRules struct {
	MinLength         int               `json:"min_length"`
	MaxLength         int               `json:"max_length"`
	ReservedNames     []string          `json:"reserved_names"`
	ReservedFragments []string          `json:"reserved_fragments"`
	BlockedFragments  []string          `json:"blocked_fragments"`
	BlockedWords      []string          `json:"blocked_words"`
	CharacterFolds    map[string]string `json:"character_folds"`
	LeetFolds         map[string]string `json:"leet_folds"`
	MaxCombiningMarks int               `json:"max_combining_marks"`
	DisallowHan       bool              `json:"disallow_han"`
}

var usernamePolicy = func() usernameRules {
	var rules usernameRules
	if err := json.Unmarshal(usernamePolicyJSON, &rules); err != nil {
		panic(err)
	}
	return rules
}()

func (s *Server) usernameRules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, usernamePolicy)
}

func usernameProblem(raw string) string {
	if !utf8.ValidString(raw) {
		return "用户名格式不正确"
	}
	chars := []rune(raw)
	marks := 0
	for i, char := range chars {
		// ZWJ is useful in family/profession emoji, but must not hide letters.
		if char == '\u200d' && emojiJoiner(chars, i) {
			marks = 0
			continue
		}
		variation := (char == '\ufe0e' || char == '\ufe0f') && i > 0 &&
			(unicode.IsSymbol(chars[i-1]) || chars[i-1] >= '0' && chars[i-1] <= '9' || chars[i-1] == '#' || chars[i-1] == '*')
		if !unicode.IsGraphic(char) || unicode.IsSpace(char) && char != ' ' ||
			char == utf8.RuneError || char == '\u2800' ||
			(unicode.Is(unicode.Other_Default_Ignorable_Code_Point, char) || unicode.Is(unicode.Variation_Selector, char)) && !variation {
			return "用户名不能包含换行、控制字符或不可见字符"
		}
		if unicode.IsMark(char) {
			marks++
			if i == 0 || chars[i-1] == ' ' || marks > usernamePolicy.MaxCombiningMarks {
				return "用户名不能以组合符号开头或包含过多叠加符号"
			}
		} else {
			marks = 0
		}
	}
	// Compatibility normalization also reveals small-form brackets/slashes.
	if strings.ContainsAny(norm.NFKD.String(raw), "<>`\\/∕⁄⧵∖") {
		return "用户名不能包含尖括号、斜杠或反引号"
	}
	username := strings.Trim(raw, " ")
	if count := utf8.RuneCountInString(username); count < usernamePolicy.MinLength || count > usernamePolicy.MaxLength {
		return "用户名需为 1–32 个字符"
	}
	if usernamePolicy.DisallowHan && usernameHasChinese(username) {
		return "新用户名不能包含中文，旧用户名可保留原样"
	}
	// Normalize compatibility forms, accents and selected visual lookalikes.
	// Preserve the user's spelling for display; only the comparison key changes.
	key, words := usernameKeys(username)
	if key == "" {
		visible := false
		for _, char := range username {
			visible = visible || unicode.IsSymbol(char)
		}
		if !visible {
			return "用户名需包含文字、数字或表情"
		}
	}
	// Digits inserted between Chinese characters must not hide a phrase.
	phraseKey := strings.Map(func(char rune) rune {
		if unicode.IsNumber(char) {
			return -1
		}
		return char
	}, key)
	phraseKeys := []string{key, phraseKey, usernameLeetKey(key), usernameLeetKey(strings.Join(words, ""))}
	for _, fragment := range usernamePolicy.ReservedFragments {
		for _, candidate := range phraseKeys {
			if strings.Contains(candidate, fragment) {
				return "用户名不能使用官方、客服或管理员等保留名称"
			}
		}
	}
	if usernameWordMatch(key, words, usernamePolicy.ReservedNames) {
		return "用户名不能使用官方、客服或管理员等保留名称"
	}
	for _, fragment := range usernamePolicy.BlockedFragments {
		for _, candidate := range phraseKeys {
			if strings.Contains(candidate, fragment) {
				return "用户名包含不合规内容，请更换"
			}
		}
	}
	if usernameWordMatch(key, words, usernamePolicy.BlockedWords) {
		return "用户名包含不合规内容，请更换"
	}
	return ""
}

func usernameHasChinese(value string) bool {
	// Check original Han and compatibility forms such as circled ideographs.
	return strings.ContainsFunc(value, func(char rune) bool { return unicode.Is(unicode.Han, char) }) ||
		strings.ContainsFunc(norm.NFKD.String(value), func(char rune) bool { return unicode.Is(unicode.Han, char) })
}

func usernameUpdateProblem(raw, existing string) string {
	// Grandfather only the exact current value. Never authorize another name
	// or restore a former Chinese name after the user has changed it.
	if raw == existing && usernameHasChinese(existing) {
		return ""
	}
	return usernameProblem(raw)
}

func emojiJoiner(chars []rune, i int) bool {
	left := i - 1
	for left >= 0 && (unicode.IsMark(chars[left]) || chars[left] >= 0x1f3fb && chars[left] <= 0x1f3ff) {
		left--
	}
	return left >= 0 && i+1 < len(chars) && unicode.Is(unicode.So, chars[left]) && unicode.Is(unicode.So, chars[i+1])
}

func usernameKeys(username string) (string, []string) {
	var key, tokens strings.Builder
	for _, char := range norm.NFKD.String(username) {
		char = unicode.ToLower(char)
		if folded, ok := usernamePolicy.CharacterFolds[string(char)]; ok {
			char = []rune(folded)[0]
		}
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			key.WriteRune(char)
		}
		if char >= 'a' && char <= 'z' || unicode.IsNumber(char) || usernamePolicy.LeetFolds[string(char)] != "" {
			tokens.WriteRune(char)
		} else if !unicode.IsMark(char) {
			tokens.WriteByte(' ')
		}
	}
	return key.String(), strings.Fields(tokens.String())
}

func usernameWordMatch(key string, words, blocked []string) bool {
	candidates := append(append([]string{}, words...), key, strings.Join(words, ""))
	for _, candidate := range candidates {
		trimmed := strings.TrimFunc(candidate, unicode.IsNumber)
		for _, variant := range []string{candidate, trimmed, usernameLeetKey(candidate), usernameLeetKey(trimmed)} {
			for _, word := range blocked {
				if variant == word {
					return true
				}
			}
		}
	}
	return false
}

func usernameLeetKey(value string) string {
	var key strings.Builder
	for _, char := range value {
		if replacement := usernamePolicy.LeetFolds[string(char)]; replacement != "" {
			key.WriteString(replacement)
		} else {
			key.WriteRune(char)
		}
	}
	return key.String()
}
