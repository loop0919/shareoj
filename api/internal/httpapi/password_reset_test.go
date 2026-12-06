package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/smithy-go"
	"judge/api/internal/database"
	"judge/api/internal/httpapi"
)

type passwordResetStub struct {
	cognitoStub
	forgot  func(*cognitoidentityprovider.ForgotPasswordInput) (*cognitoidentityprovider.ForgotPasswordOutput, error)
	confirm func(*cognitoidentityprovider.ConfirmForgotPasswordInput) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error)
}

func (s passwordResetStub) ForgotPassword(_ context.Context, in *cognitoidentityprovider.ForgotPasswordInput, _ ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.ForgotPasswordOutput, error) {
	return s.forgot(in)
}

func (s passwordResetStub) ConfirmForgotPassword(_ context.Context, in *cognitoidentityprovider.ConfirmForgotPasswordInput, _ ...func(*cognitoidentityprovider.Options)) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error) {
	return s.confirm(in)
}

func TestPasswordResetFlowSignsOutEverySession(t *testing.T) {
	check := func(clientID, username, hash *string) {
		t.Helper()
		if aws.ToString(clientID) != "client" || aws.ToString(username) != "user@example.com" || aws.ToString(hash) != "4zqhOFl0JivfkWh1VINyOJyrDTdsinJktzPUT+t0plg=" {
			t.Fatal("wrong reset client, username or secret hash")
		}
	}
	client := passwordResetStub{
		forgot: func(in *cognitoidentityprovider.ForgotPasswordInput) (*cognitoidentityprovider.ForgotPasswordOutput, error) {
			check(in.ClientId, in.Username, in.SecretHash)
			return &cognitoidentityprovider.ForgotPasswordOutput{}, nil
		},
		confirm: func(in *cognitoidentityprovider.ConfirmForgotPasswordInput) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error) {
			check(in.ClientId, in.Username, in.SecretHash)
			if aws.ToString(in.ConfirmationCode) != "123456" || aws.ToString(in.Password) != "NewPassword123!" {
				t.Fatal("wrong confirmation code or password")
			}
			return &cognitoidentityprovider.ConfirmForgotPasswordOutput{}, nil
		},
	}
	var signedOut []string
	signOut := func(_ context.Context, email string) error {
		signedOut = append(signedOut, email)
		return nil
	}
	h := httpapi.NewHandler(httpapi.AuthConfig{Client: client, ClientID: "client", ClientSecret: "secret", SignOut: signOut})
	for _, tc := range []struct{ path, body, response string }{
		{"forgot-password", `{"email":" User@Example.com "}`, "{\"sent\":true}\n"},
		{"confirm-forgot-password", `{"email":"user@example.com","code":"123456","password":"NewPassword123!"}`, "{\"reset\":true,\"signedOut\":true}\n"},
	} {
		w := authRequest(h, "/auth/"+tc.path, tc.body)
		if w.Code != 200 || w.Body.String() != tc.response {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("password reset must be uncached and must not log in")
		}
	}
	if len(signedOut) != 1 || signedOut[0] != "user@example.com" {
		t.Fatalf("signed out %q", signedOut)
	}
}

func TestPasswordResetReportsSessionsLeftSignedIn(t *testing.T) {
	client := passwordResetStub{confirm: func(*cognitoidentityprovider.ConfirmForgotPasswordInput) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error) {
		return &cognitoidentityprovider.ConfirmForgotPasswordOutput{}, nil
	}}
	const body = `{"email":"user@example.com","code":"123456","password":"NewPassword123!"}`
	failing := func(context.Context, string) error {
		return &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "private diagnostics"}
	}
	for name, signOut := range map[string]func(context.Context, string) error{"failed": failing, "unconfigured": nil} {
		w := authRequest(httpapi.NewHandler(httpapi.AuthConfig{Client: client, ClientID: "client", SignOut: signOut}), "/auth/confirm-forgot-password", body)
		// The password has changed either way, so the reset still succeeds and only the sign-out is reported.
		if w.Code != 200 || w.Body.String() != "{\"reset\":true,\"signedOut\":false}\n" {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}

func TestPasswordResetRejectsInvalidInput(t *testing.T) {
	signOut := func(context.Context, string) error {
		t.Fatal("invalid input signed out a user")
		return nil
	}
	h := httpapi.NewHandler(httpapi.AuthConfig{Client: passwordResetStub{}, ClientID: "client", SignOut: signOut})
	for _, tc := range []struct{ path, body string }{
		{"forgot-password", `{"email":"not-email"}`},
		{"forgot-password", `{"email":"Name <user@example.com>"}`},
		{"forgot-password", `{"email":"user@example.com","password":"NewPassword123!"}`},
		{"forgot-password", `{"email":"user@example.com","code":"123456"}`},
		{"confirm-forgot-password", `{"email":"user@example.com","code":"","password":"NewPassword123!"}`},
		{"confirm-forgot-password", `{"email":"user@example.com","code":"123 456","password":"NewPassword123!"}`},
		{"confirm-forgot-password", `{"email":"user@example.com","code":"123456","password":"short"}`},
		{"confirm-forgot-password", `{"email":"user@example.com","code":"123456"}`},
	} {
		// A stub method would panic if validation unexpectedly reached Cognito.
		if w := authRequest(h, "/auth/"+tc.path, tc.body); w.Code != 400 {
			t.Fatalf("%s %s: %d %s", tc.path, tc.body, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/auth/forgot-password", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("content type: %d", w.Code)
	}
	if w := authRequest(httpapi.NewHandler(), "/auth/forgot-password", `{}`); w.Code != 503 {
		t.Fatalf("unconfigured: %d", w.Code)
	}
}

func TestPasswordResetErrorsAreSanitized(t *testing.T) {
	for _, tc := range []struct {
		action, code string
		status       int
		response     string
	}{
		// Do not reveal whether an address has a password account that can receive a code.
		{"forgot-password", "UserNotFoundException", 200, "sent"},
		{"forgot-password", "NotAuthorizedException", 200, "sent"},
		{"forgot-password", "InvalidParameterException", 200, "sent"},
		{"forgot-password", "LimitExceededException", 429, "too_many_requests"},
		{"forgot-password", "CodeDeliveryFailureException", 502, "authentication_unavailable"},
		{"confirm-forgot-password", "CodeMismatchException", 400, "invalid_confirmation"},
		{"confirm-forgot-password", "ExpiredCodeException", 400, "invalid_confirmation"},
		{"confirm-forgot-password", "UserNotFoundException", 400, "invalid_confirmation"},
		{"confirm-forgot-password", "InvalidPasswordException", 400, "invalid_password"},
		{"confirm-forgot-password", "TooManyFailedAttemptsException", 429, "too_many_requests"},
	} {
		t.Run(tc.action+tc.code, func(t *testing.T) {
			err := &smithy.GenericAPIError{Code: tc.code, Message: "private diagnostics"}
			client := passwordResetStub{
				forgot: func(*cognitoidentityprovider.ForgotPasswordInput) (*cognitoidentityprovider.ForgotPasswordOutput, error) {
					return nil, err
				},
				confirm: func(*cognitoidentityprovider.ConfirmForgotPasswordInput) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error) {
					return nil, err
				},
			}
			signOut := func(context.Context, string) error {
				t.Fatal("a failed reset signed out the user")
				return nil
			}
			body := `{"email":"user@example.com"}`
			if tc.action == "confirm-forgot-password" {
				body = `{"email":"user@example.com","code":"123456","password":"NewPassword123!"}`
			}
			w := authRequest(httpapi.NewHandler(httpapi.AuthConfig{Client: client, ClientID: "client", SignOut: signOut}), "/auth/"+tc.action, body)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.response) || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestPasswordResetSharesRegistrationQuota(t *testing.T) {
	sent := 0
	client := passwordResetStub{
		forgot: func(*cognitoidentityprovider.ForgotPasswordInput) (*cognitoidentityprovider.ForgotPasswordOutput, error) {
			sent++
			return &cognitoidentityprovider.ForgotPasswordOutput{}, nil
		},
		confirm: func(*cognitoidentityprovider.ConfirmForgotPasswordInput) (*cognitoidentityprovider.ConfirmForgotPasswordOutput, error) {
			return &cognitoidentityprovider.ConfirmForgotPasswordOutput{}, nil
		},
	}
	quota := &quotaRecorder{}
	h := httpapi.NewHandler(httpapi.AuthConfig{Client: client, ClientID: "client", Registrations: quota})
	send := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.RemoteAddr = "203.0.113.7"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := send("/auth/forgot-password", `{"email":"User@Example.com"}`); w.Code != 200 || len(quota.calls) != 1 || quota.calls[0] != "203.0.113.7 user@example.com" {
		t.Fatalf("forgot: %d %q", w.Code, quota.calls)
	}
	// Confirmation sends no email, so it does not spend the quota.
	if w := send("/auth/confirm-forgot-password", `{"email":"user@example.com","code":"123456","password":"NewPassword123!"}`); w.Code != 200 || len(quota.calls) != 1 {
		t.Fatalf("confirm: %d %q", w.Code, quota.calls)
	}
	quota.err = &database.RegistrationQuotaError{RetryAfter: 42}
	w := send("/auth/forgot-password", `{"email":"user@example.com"}`)
	if w.Code != 429 || w.Header().Get("Retry-After") != "42" || !strings.Contains(w.Body.String(), "too_many_requests") {
		t.Fatalf("limited: %d %q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	quota.err = errors.New("private database failure")
	if w := send("/auth/forgot-password", `{"email":"user@example.com"}`); w.Code != 503 || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("quota failure: %d %s", w.Code, w.Body.String())
	}
	if sent != 1 {
		t.Fatalf("a refused request reached Cognito: %d", sent)
	}
}
