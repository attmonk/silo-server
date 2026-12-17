package apiv2

import (
	"context"
	"errors"
	"net/http"

	"github.com/Silo-Server/silo-server/internal/matrixchat"
)

type NativeChatOutput struct{ Body matrixchat.NativeHistory }
type NativeChatInput struct {
	Body struct {
		ID      string `json:"id" format:"uuid" doc:"New random version 4 UUID for each message. Reuse only for status checks."`
		Message string `json:"message,omitempty" maxLength:"2000"`
		Poll    bool   `json:"poll"`
	}
}

func registerNativeChat(reg *Registry) {
	read := supportChatUserOperation(http.MethodGet, "/native", "getNativeSupportChat", "Read the active profile's latest 100 bot exchanges from the last 30 days. Disabled unless the account has pilot access.")
	Register(reg, read, func(ctx context.Context, _ *struct{}) (*NativeChatOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Support chat")
		}
		data, err := reg.deps.MatrixSupport.NativeHistory(ctx, a)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &NativeChatOutput{Body: data}, nil
	})
	send := supportChatUserOperation(http.MethodPost, "/native", "sendNativeSupportMessage", "Send one message to the isolated support bot or check a pending reply. Silo processes message text outside Matrix encryption. Read history after an uncertain submission.")
	send.RetrySafety = RetrySafetyNonRetryable
	send.DemoRestricted = true
	Register(reg, send, func(ctx context.Context, in *NativeChatInput) (*NativeChatOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Support chat")
		}
		data, err := reg.deps.MatrixSupport.NativeMessage(ctx, a, in.Body.ID, in.Body.Message, in.Body.Poll)
		if errors.Is(err, matrixchat.ErrNativeBusy) {
			return nil, NewProblem(TypeConflict, "Another support message is pending or the rate limit was reached.")
		}
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &NativeChatOutput{Body: data}, nil
	})
	clearChat := supportChatUserOperation(http.MethodDelete, "/native", "clearNativeSupportChat", "Clear this profile's Silo chat and abandon pending responses. Matrix rooms are unchanged. Never automatically retry.")
	clearChat.RetrySafety = RetrySafetyNonRetryable
	clearChat.DemoRestricted = true
	Register(reg, clearChat, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Support chat")
		}
		if err = reg.deps.MatrixSupport.ClearNative(ctx, a); err != nil {
			return nil, supportChatProblem(err)
		}
		return nil, nil
	})
}
