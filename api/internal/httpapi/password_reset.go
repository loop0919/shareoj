package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/smithy-go"
)

type passwordResetClient interface {
	ForgotPassword(context.Context, *cognitoidentityprovider.ForgotPasswordInput, ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.ForgotPasswordOutput, error)
	ConfirmForgotPassword(context.Context, *cognitoidentityprovider.ConfirmForgotPasswordInput, ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error)
}

// passwordResetは忘れたパスワードを、メールで届いた確認コードで再設定する。
// 再設定できたら、古いパスワードで作られたセッションをすべて終了する。
func (a AuthConfig) passwordReset(w http.ResponseWriter, r *http.Request) {
	if !a.available(w) {
		return
	}
	client, ok := a.Client.(passwordResetClient)
	if !ok {
		authError(w, 503, "authentication_unavailable")
		return
	}
	input, email, secretHash, ok := a.readRegistration(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	switch r.URL.Path {
	case "/auth/forgot-password":
		if input.Password != "" || input.Code != "" {
			authError(w, 400, "invalid_request")
			return
		}
		if !a.consumeRegistration(ctx, w, r, email) {
			return
		}
		out, err := client.ForgotPassword(ctx, &cognitoidentityprovider.ForgotPasswordInput{
			ClientId: aws.String(a.ClientID), SecretHash: secretHash, Username: aws.String(email),
		})
		if err != nil {
			registrationError(w, err, "forgot")
			return
		}
		if out == nil {
			authError(w, 502, "authentication_unavailable")
			return
		}
		writeAuthJSON(w, 200, map[string]bool{"sent": true})
	case "/auth/confirm-forgot-password":
		code := strings.TrimSpace(input.Code)
		if !validConfirmationCode(code) {
			authError(w, 400, "invalid_request")
			return
		}
		if !validSignupPassword(input.Password) {
			authError(w, 400, "invalid_password")
			return
		}
		out, err := client.ConfirmForgotPassword(ctx, &cognitoidentityprovider.ConfirmForgotPasswordInput{
			ClientId: aws.String(a.ClientID), SecretHash: secretHash, Username: aws.String(email), ConfirmationCode: aws.String(code), Password: aws.String(input.Password),
		})
		if err != nil {
			registrationError(w, err, "reset")
			return
		}
		if out == nil {
			authError(w, 502, "authentication_unavailable")
			return
		}
		writeAuthJSON(w, 200, map[string]bool{"reset": true, "signedOut": a.signOutEverywhere(r.Context(), email)})
	}
}

// signOutEverywhereはパスワードを変えた後に呼ぶ。パスワードはもう変わっているので、
// 失敗しても再設定は取り消さず、終了できなかったことだけを返す。
func (a AuthConfig) signOutEverywhere(ctx context.Context, email string) bool {
	if a.SignOut == nil {
		return false
	}
	// 利用者が応答を待たずに離れても、セッションの終了は最後まで試す。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := a.SignOut(ctx, email); err != nil {
		code := "unknown"
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			code = apiErr.ErrorCode()
		}
		log.Printf("Password reset could not sign out sessions: %s", code)
		return false
	}
	return true
}
