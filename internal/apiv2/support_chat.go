package apiv2

import (
	"context"
	"errors"
	"net/http"

	"github.com/Silo-Server/silo-server/internal/auth"
	"github.com/Silo-Server/silo-server/internal/matrixchat"
)

type SupportChatCapabilitiesOutput struct {
	Status       int
	ETag         string `header:"ETag"`
	CacheControl string `header:"Cache-Control"`
	Body         Capability
}

type SupportChatConnection struct {
	HomeserverURL string `json:"homeserver_url" format:"uri"`
	ServerName    string `json:"server_name"`
	BotUserID     string `json:"bot_user_id"`
	ElementURL    string `json:"element_url" format:"uri"`
	BindingID     string `json:"binding_id,omitempty"`
	MatrixUserID  string `json:"matrix_user_id,omitempty"`
	RoomID        string `json:"room_id,omitempty"`
	RoomPending   bool   `json:"room_pending"`
}
type SupportChatConnectionOutput struct{ Body SupportChatConnection }
type SupportChatChallenge struct {
	Challenge string `json:"challenge"`
	ExpiresIn int    `json:"expires_in"`
}
type SupportChatChallengeOutput struct{ Body SupportChatChallenge }
type SupportChatLinkInput struct {
	Body struct {
		Challenge         string `json:"challenge" minLength:"32" maxLength:"128" writeOnly:"true"`
		MatrixServerName  string `json:"matrix_server_name" minLength:"1" maxLength:"255"`
		OpenIDAccessToken string `json:"openid_access_token" minLength:"1" maxLength:"8192" writeOnly:"true"`
	}
}

func supportChatActor(ctx context.Context) (matrixchat.Actor, error) {
	c := claimsFrom(ctx)
	if !c.IsOwnLoginSession() || c.TokenType != auth.TokenTypeAccess {
		return matrixchat.Actor{}, NewProblem(TypePermissionDenied, "A personal login session is required.")
	}
	return matrixchat.Actor{UserID: c.UserID, ProfileID: profileFrom(ctx), SessionID: c.SessionID}, nil
}

func supportChatProblem(err error) error {
	switch {
	case errors.Is(err, matrixchat.ErrInvalidProof), errors.Is(err, matrixchat.ErrDenied), errors.Is(err, matrixchat.ErrProfileMissing):
		return NewProblem(TypePermissionDenied, "Support chat authorization could not be verified.")
	case errors.Is(err, matrixchat.ErrConflict):
		return NewProblem(TypeConflict, "The Matrix identity or room is already bound.")
	case errors.Is(err, matrixchat.ErrInvalidConfig):
		return NewProblem(TypeValidationFailed, "Use distinct service keys and HTTPS origins with a matching Matrix server and bot identity.")
	case errors.Is(err, matrixchat.ErrUnavailable):
		return unavailable("Matrix support chat")
	}
	return serviceProblem(err)
}

func supportChatConnection(config matrixchat.Config, link *matrixchat.Link) SupportChatConnection {
	out := SupportChatConnection{HomeserverURL: config.HomeserverURL, ServerName: config.ServerName, BotUserID: config.BotUserID, ElementURL: config.ElementURL}
	if link != nil {
		out.BindingID = link.BindingID
		out.MatrixUserID = link.MatrixUserID
		out.RoomID = link.RoomID
		out.RoomPending = link.Pending
	}
	return out
}

func registerSupportChat(reg *Registry) {
	op := Operation{Operation: humaOp(http.MethodGet, Prefix+"/support-chat/capabilities", "getSupportChatCapabilities", "support-chat", "Discover whether Matrix support chat is configured. This does not imply worker health or native-client chat support."), Class: ClassPublic, ServiceBacked: true}
	op.Metadata = map[string]any{metaAttachSession: true}
	Register(reg, op, func(ctx context.Context, _ *CapabilityInput) (*SupportChatCapabilitiesOutput, error) {
		enabled := false
		actor, _ := supportChatActor(ctx)
		if svc := reg.deps.MatrixSupport; svc != nil {
			var err error
			enabled, err = svc.Visible(ctx, actor.UserID)
			if err != nil {
				return nil, supportChatProblem(err)
			}
		}
		return &SupportChatCapabilitiesOutput{Body: Capability{State: configuredCapabilityState(enabled)}}, nil
	})
	registerNativeChat(reg)
	registerSupportChatConnection(reg)
	registerSupportDevice(reg)
	registerSupportChatLinking(reg)
	registerSupportChatRoom(reg)
	registerSupportChatService(reg)
	registerAdminSupportChat(reg)
}

// grantedRefusedSupportChat keeps support chat with the person's own apps: it
// links the profile to an outside Matrix account and its private support room.
var grantedRefusedSupportChat = grantedApp(decideRefused("refused by decision: support chat links the profile to an outside Matrix account and its private support room, which stay with the person's own apps"))

func supportChatUserOperation(method, path, id, summary string) Operation {
	return Operation{Operation: humaOp(method, Prefix+"/support-chat"+path, id, "support-chat", summary), Class: ClassProfileScoped, ServiceBacked: true, SameOrigin: true, Origins: grantedRefusedSupportChat}
}

func registerSupportChatConnection(reg *Registry) {
	Register(reg, supportChatUserOperation(http.MethodGet, "/connection", "getSupportChatConnection", "Read this personal login and household profile's Matrix link and canonical support room."), func(ctx context.Context, _ *struct{}) (*SupportChatConnectionOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		config, link, err := reg.deps.MatrixSupport.Connection(ctx, a)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatConnectionOutput{Body: supportChatConnection(config, link)}, nil
	})
}

func registerSupportChatLinking(reg *Registry) {
	challenge := supportChatUserOperation(http.MethodPost, "/link-challenges", "beginSupportChatLink", "Issue a five-minute, single-use Matrix linking challenge bound to this login and profile. A newer challenge replaces the previous one; do not retry automatically after an uncertain response.")
	challenge.RetrySafety = RetrySafetyNonRetryable
	challenge.DemoRestricted = true
	Register(reg, challenge, func(ctx context.Context, _ *struct{}) (*SupportChatChallengeOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		value, err := reg.deps.MatrixSupport.BeginLink(ctx, a)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatChallengeOutput{Body: SupportChatChallenge{Challenge: value.Challenge, ExpiresIn: value.ExpiresIn}}, nil
	})
	linkOp := supportChatUserOperation(http.MethodPost, "/connection", "linkSupportChatAccount", "Consume the login-bound challenge and a fresh Matrix OpenID proof at the approved homeserver. Proofs cannot be reused or silently reassign another profile's identity. Read connection after an uncertain response; do not retry automatically.")
	linkOp.RetrySafety = RetrySafetyNonRetryable
	linkOp.DemoRestricted = true
	Register(reg, linkOp, func(ctx context.Context, in *SupportChatLinkInput) (*SupportChatConnectionOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		if _, err = reg.deps.MatrixSupport.CompleteLink(ctx, a, in.Body.Challenge, in.Body.MatrixServerName, in.Body.OpenIDAccessToken); err != nil {
			return nil, supportChatProblem(err)
		}
		config, link, err := reg.deps.MatrixSupport.Connection(ctx, a)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatConnectionOutput{Body: supportChatConnection(config, link)}, nil
	})
	unlink := supportChatUserOperation(http.MethodDelete, "/connection", "unlinkSupportChatAccount", "Remove this profile's current Matrix link and pending challenges. Do not retry automatically after an uncertain response: a delayed retry could remove a newly linked identity. Read connection state instead. Existing Matrix messages and unrelated Element devices are not deleted or revoked.")
	unlink.RetrySafety = RetrySafetyNonRetryable
	unlink.DemoRestricted = true
	Register(reg, unlink, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		if err = reg.deps.MatrixSupport.Unlink(ctx, a); err != nil {
			return nil, supportChatProblem(err)
		}
		return nil, nil
	})
}

func registerSupportChatRoom(reg *Registry) {
	room := supportChatUserOperation(http.MethodPost, "/room", "createSupportChatRoom", "Request the worker-created encrypted support room. Concurrent requests coalesce on one pending binding. Uncertain worker outcomes retain that identity for reconciliation; they never create another room identity.")
	room.RetrySafety = RetrySafetyCoalescing
	room.DefaultStatus = http.StatusAccepted
	room.DemoRestricted = true
	Register(reg, room, func(ctx context.Context, _ *struct{}) (*SupportChatConnectionOutput, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		if _, err = reg.deps.MatrixSupport.RequestRoom(ctx, a); err != nil {
			return nil, supportChatProblem(err)
		}
		config, link, err := reg.deps.MatrixSupport.Connection(ctx, a)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatConnectionOutput{Body: supportChatConnection(config, link)}, nil
	})
}

type SupportDeviceInput struct {
	Body struct {
		BindingID string `json:"binding_id" format:"uuid"`
		Device    string `json:"device" minLength:"1" maxLength:"255"`
		Master    string `json:"master" minLength:"43" maxLength:"43"`
		BotMaster string `json:"bot_master" minLength:"43" maxLength:"43"`
	}
}

func registerSupportDevice(reg *Registry) {
	op := supportChatUserOperation(http.MethodPost, "/verify-device", "verifySupportChatDevice", "Compare the current profile's linked Matrix identity and bot public keys with the enrolled worker. Requires a signed device in the current private room.")
	op.DemoRestricted = true
	op.RetrySafety = RetrySafetyNaturalIdempotent
	Register(reg, op, func(ctx context.Context, in *SupportDeviceInput) (*struct{}, error) {
		a, err := supportChatActor(ctx)
		if err != nil {
			return nil, err
		}
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		b := in.Body
		if err := reg.deps.MatrixSupport.EnrollDevice(ctx, a, b.BindingID, b.Device, b.Master, b.BotMaster); err != nil {
			return nil, supportChatProblem(err)
		}
		return nil, nil
	})
}
