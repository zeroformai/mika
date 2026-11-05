package host

import (
	"bytes"
	_ "embed"
	"fmt"
	"html/template"
)

//go:embed email_template.html
var emailMessageHTML string

//go:embed email_logo.png
var emailLogoPNG []byte

var emailMessageTemplate = template.Must(template.New("verification-email").Parse(emailMessageHTML))

func verificationMessage(purpose, code string) (string, string, error) {
	action, description := "注册账号", "您正在创建 Mika 账号。"
	if purpose == "verify" {
		action, description = "验证已有账号的邮箱", "您正在验证 Mika 账号的邮箱，验证后即可继续使用。"
	}
	if purpose == "login" {
		action, description = "登录账号并验证身份", "您正在登录 Mika 账号，请使用下方验证码验证身份。"
	}
	text := fmt.Sprintf("Mika 邮箱验证\n\n你正在%s。\n\n你的 Mika 邮箱验证码是：%s\n\n验证码 10 分钟内有效，请在刚才的验证页面输入。\n请勿向他人透露验证码。Mika 不会向您索取验证码或登录密码。\n如果这不是你本人的操作，请忽略此邮件。\n\n此邮件由系统自动发送，请勿直接回复。\n需要帮助请联系 contact@gravitychat.top。", action, code)
	var html bytes.Buffer
	err := emailMessageTemplate.Execute(&html, struct{ Description, Code string }{description, code})
	return text, html.String(), err
}
