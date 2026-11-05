package host

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestUsernameCompliance(t *testing.T) {
	data, err := os.ReadFile("testdata/username_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Input   string `json:"input"`
		Problem string `json:"problem"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	messages := map[string]string{
		"": "", "length": "用户名需为 1–32 个字符",
		"invisible": "用户名不能包含换行、控制字符或不可见字符",
		"symbols":   "用户名不能包含尖括号、斜杠或反引号",
		"visible":   "用户名需包含文字、数字或表情",
		"reserved":  "用户名不能使用官方、客服或管理员等保留名称",
		"content":   "用户名包含不合规内容，请更换",
		"combining": "用户名不能以组合符号开头或包含过多叠加符号",
		"chinese":   "新用户名不能包含中文，旧用户名可保留原样",
	}
	s, handler := securityServer(t)
	user := securityAccount(t, s, "username@example.com", "password-a1")
	cookie := securitySession(t, s, user)
	if rec := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(`{"username":"Alice"}`), cookie); rec.Code != http.StatusOK {
		t.Fatalf("initial username: %d %s", rec.Code, rec.Body.String())
	}
	for _, tc := range cases {
		t.Run(tc.Input, func(t *testing.T) {
			want, ok := messages[tc.Problem]
			if !ok {
				t.Fatalf("unknown category %q", tc.Problem)
			}
			if got := usernameProblem(tc.Input); got != want {
				t.Fatalf("problem = %q, want %q", got, want)
			}
			if want == "" {
				return
			}
			body, _ := json.Marshal(map[string]string{"username": tc.Input})
			rec := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(string(body)), cookie)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
				t.Fatalf("API response = %d %s", rec.Code, rec.Body.String())
			}
			stored, _, err := s.store.UserByEmail(user.Email)
			if err != nil || stored.Username != "Alice" {
				t.Fatalf("rejected request changed profile: %#v, %v", stored, err)
			}
		})
	}
	for _, valid := range []bool{true, false} {
		length := 32
		if !valid {
			length++
		}
		if got := usernameProblem(strings.Repeat("🌸", length)); (got == "") != valid {
			t.Errorf("%d Unicode characters: %q", length, got)
		}
	}
	if got := usernameProblem(string([]byte{0xff})); got != "用户名格式不正确" {
		t.Errorf("invalid UTF-8: %q", got)
	}
	for _, tc := range cases {
		if tc.Problem != "" {
			continue
		}
		body, _ := json.Marshal(map[string]string{"username": tc.Input})
		rec := authed(handler, http.MethodPatch, "/api/me", strings.NewReader(string(body)), cookie)
		stored, _, err := s.store.UserByEmail(user.Email)
		if rec.Code != http.StatusOK || err != nil || stored.Username != strings.Trim(tc.Input, " ") {
			t.Errorf("valid username %q = %d %s, stored %#v, %v", tc.Input, rec.Code, rec.Body.String(), stored, err)
		}
	}
}

func TestUsernamePolicyEndpoint(t *testing.T) {
	s, handler := securityServer(t)
	if got := authed(handler, http.MethodGet, "/api/username-policy", nil, nil); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous policy = %d", got.Code)
	}
	user := securityAccount(t, s, "policy@example.com", "password-a1")
	rec := authed(handler, http.MethodGet, "/api/username-policy", nil, securitySession(t, s, user))
	var got usernameRules
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.BlockedFragments) == 0 || len(got.ReservedNames) == 0 || got.MaxLength != 32 || !got.DisallowHan {
		t.Fatalf("policy response = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUsernameStoreValidation(t *testing.T) {
	store := openTestStore(t)
	user, err := store.CreateUser("store-policy@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateUsername(user.ID, "  Alice👩🏽‍💻  "); err != nil {
		t.Fatal(err)
	}
	before, _, err := store.UserByEmail(user.Email)
	if err != nil || before.Username != "Alice👩🏽‍💻" {
		t.Fatalf("stored username = %#v, %v", before, err)
	}
	for _, invalid := range []string{"𝒶𝒹𝓂𝒾𝓃", "adm1n", "色1情", "\u2060", "", "a\u0301\u0302\u0303\u0304\u0305"} {
		if err := store.UpdateUsername(user.ID, invalid); err == nil {
			t.Errorf("store accepted invalid username %q", invalid)
		}
		after, _, err := store.UserByEmail(user.Email)
		if err != nil || after.Username != before.Username || after.UpdatedAt != before.UpdatedAt {
			t.Fatalf("rejected update changed stored profile: %#v, %v", after, err)
		}
	}
}

func TestUsernameVocabulary(t *testing.T) {
	for _, words := range [][]string{usernamePolicy.ReservedNames, usernamePolicy.ReservedFragments, usernamePolicy.BlockedWords, usernamePolicy.BlockedFragments} {
		for _, word := range words {
			key, _ := usernameKeys(word)
			if key != word {
				t.Errorf("policy term %q is not canonical: %q", word, key)
			}
			for _, variant := range []string{word, strings.ToUpper(word), strings.Join(strings.Split(word, ""), "-")} {
				if message := usernameProblem(variant); message != "用户名不能使用官方、客服或管理员等保留名称" && message != "用户名包含不合规内容，请更换" && message != "新用户名不能包含中文，旧用户名可保留原样" {
					t.Errorf("policy term %q bypassed validation: %q", variant, message)
				}
			}
		}
	}
}
