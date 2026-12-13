package apiv2

import (
	"context"
	"net/http"

	"github.com/Silo-Server/silo-server/internal/matrixchat"
)

type SupportChatAdmissionInput struct {
	ServiceKey string `header:"X-Silo-Support-Key" doc:"Dedicated support-worker credential; Silo logins and API keys do not substitute for it"`
	Body       struct {
		Sender string `json:"sender" minLength:"1" maxLength:"255"`
		Bot    string `json:"bot" minLength:"1" maxLength:"255"`
		RoomID string `json:"room_id" minLength:"1" maxLength:"255"`
	}
}
type SupportChatAdmission struct {
	Admitted  bool   `json:"admitted"`
	BindingID string `json:"binding_id,omitempty"`
}
type SupportChatAdmissionOutput struct{ Body SupportChatAdmission }
type SupportChatRoomCompletionInput struct {
	ServiceKey string `header:"X-Silo-Support-Key"`
	Body       struct {
		BindingID string `json:"binding_id" format:"uuid"`
		Challenge string `json:"challenge" minLength:"32" maxLength:"128" writeOnly:"true"`
		RoomID    string `json:"room_id" minLength:"2" maxLength:"255"`
	}
}

type SupportChatRoomCheckInput struct {
	ServiceKey string `header:"X-Silo-Support-Key"`
	Body       struct {
		BindingID string `json:"binding_id" format:"uuid"`
		Challenge string `json:"challenge" minLength:"32" maxLength:"128" writeOnly:"true"`
	}
}
type SupportChatRoomAuthorization struct {
	Allowed      bool   `json:"allowed"`
	BindingID    string `json:"binding_id,omitempty"`
	MatrixUserID string `json:"matrix_user_id,omitempty"`
	RoomID       string `json:"room_id,omitempty"`
}
type SupportChatRoomAuthorizationOutput struct{ Body SupportChatRoomAuthorization }

func registerSupportChatService(reg *Registry) {
	registerSupportChatWorkerConfiguration(reg)
	serviceOp := func(path, id, summary string) Operation {
		op := Operation{Operation: humaOp(http.MethodPost, Prefix+"/support-chat"+path, id, "support-chat", summary), Class: ClassPublic, ServiceBacked: true, RetrySafety: RetrySafetyNaturalIdempotent}
		op.MaxBodyBytes = 4096
		op.Errors = []int{http.StatusForbidden, http.StatusConflict}
		return op
	}
	Register(reg, serviceOp("/admission", "checkSupportChatAdmission", "Authenticate the dedicated support worker and check current sender, bot, canonical room and profile authority. Never cache a positive response. The worker must independently verify full room membership, privacy, encryption and the actual sending device before processing and again before replying."), func(ctx context.Context, in *SupportChatAdmissionInput) (*SupportChatAdmissionOutput, error) {
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		value, err := reg.deps.MatrixSupport.Admit(ctx, in.ServiceKey, matrixchat.AdmissionRequest{Sender: in.Body.Sender, Bot: in.Body.Bot, RoomID: in.Body.RoomID})
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatAdmissionOutput{Body: SupportChatAdmission{Admitted: value.Admitted, BindingID: value.BindingID}}, nil
	})
	Register(reg, serviceOp("/room-bindings/check", "checkSupportChatRoomBinding", "Authenticate the support worker and recheck current pending room authority immediately before creation or invitation. A positive response identifies the exact binding and Matrix user. Pending responses omit room_id; completed responses return the existing canonical room for reconciliation. Expired, removed or revoked bindings cannot authorize a new room."), func(ctx context.Context, in *SupportChatRoomCheckInput) (*SupportChatRoomAuthorizationOutput, error) {
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		value, err := reg.deps.MatrixSupport.CheckRoom(ctx, in.ServiceKey, in.Body.BindingID, in.Body.Challenge)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatRoomAuthorizationOutput{Body: SupportChatRoomAuthorization{Allowed: value.Allowed, BindingID: value.BindingID, MatrixUserID: value.MatrixUserID, RoomID: value.RoomID}}, nil
	})
	Register(reg, serviceOp("/room-bindings/complete", "completeSupportChatRoomBinding", "Authenticate the support worker and consume the expiring room challenge. Exact callback replay converges on the existing room; it cannot replace a room, restore a removed link or bind against an old configuration."), func(ctx context.Context, in *SupportChatRoomCompletionInput) (*struct{}, error) {
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		err := reg.deps.MatrixSupport.CompleteRoom(ctx, in.ServiceKey, matrixchat.RoomCompletion{BindingID: in.Body.BindingID, Challenge: in.Body.Challenge, RoomID: in.Body.RoomID})
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return nil, nil
	})
}

type SupportChatWorkerConfigurationInput struct {
	ServiceKey string `header:"X-Silo-Support-Key" doc:"Dedicated worker credential; ordinary Silo logins do not substitute for it"`
}

type SupportChatWorkerConfiguration struct {
	Enabled       bool   `json:"enabled"`
	Revision      string `json:"revision,omitempty" format:"uuid"`
	HomeserverURL string `json:"homeserver_url,omitempty" format:"uri"`
	ServerName    string `json:"server_name,omitempty"`
	BotUserID     string `json:"bot_user_id,omitempty"`
	ElementURL    string `json:"element_url,omitempty" format:"uri"`
}

type SupportChatWorkerConfigurationOutput struct {
	Body SupportChatWorkerConfiguration
}

func registerSupportChatWorkerConfiguration(reg *Registry) {
	op := Operation{Operation: humaOp(http.MethodGet, Prefix+"/support-chat/worker-configuration", "getSupportChatWorkerConfiguration", "support-chat", "Authenticate the dedicated support worker and read the current administrator-approved public Matrix identity. Configured fields remain present while disabled so offline enrollment can be prepared; enabled=false forbids runtime processing. Recheck before processing and hold on revision or identity changes. No credentials are returned. Never cache this response."), Class: ClassPublic, ServiceBacked: true}
	Register(reg, op, func(ctx context.Context, in *SupportChatWorkerConfigurationInput) (*SupportChatWorkerConfigurationOutput, error) {
		if reg.deps.MatrixSupport == nil {
			return nil, unavailable("Matrix support chat")
		}
		config, err := reg.deps.MatrixSupport.WorkerConfiguration(ctx, in.ServiceKey)
		if err != nil {
			return nil, supportChatProblem(err)
		}
		return &SupportChatWorkerConfigurationOutput{Body: SupportChatWorkerConfiguration{Enabled: config.Enabled, Revision: config.Revision, HomeserverURL: config.HomeserverURL, ServerName: config.ServerName, BotUserID: config.BotUserID, ElementURL: config.ElementURL}}, nil
	})
}
