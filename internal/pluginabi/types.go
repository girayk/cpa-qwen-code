// Package pluginabi defines the CLIProxyAPI v8 C ABI constants and RPC envelopes.
package pluginabi

import (
	"encoding/json"
	"strings"
)

const (
	// ABIVersion tracks the native C ABI shape (native plugin exports).
	ABIVersion uint32 = 1
	// SchemaVersion tracks the RPC JSON contract exchanged at plugin.register.
	// Using 10 enables MultiAuthProvider / AuthProviderEntries display metadata
	// and raw management JSON responses without opting into unnecessary newer hooks.
	SchemaVersion uint32 = 10
)

const (
	MethodPluginRegister    = "plugin.register"
	MethodPluginQuiesce     = "plugin.quiesce"
	MethodPluginReconfigure = "plugin.reconfigure"
	MethodPluginShutdown    = "plugin.shutdown"

	MethodModelStatic  = "model.static"
	MethodModelForAuth = "model.for_auth"

	MethodAuthIdentifier = "auth.identifier"
	MethodAuthParse      = "auth.parse"
	MethodAuthLoginStart = "auth.login.start"
	MethodAuthLoginPoll  = "auth.login.poll"
	MethodAuthRefresh    = "auth.refresh"

	MethodExecutorIdentifier    = "executor.identifier"
	MethodExecutorExecute       = "executor.execute"
	MethodExecutorExecuteStream = "executor.execute_stream"
	MethodExecutorCountTokens   = "executor.count_tokens"

	MethodManagementRegister = "management.register"
	MethodManagementHandle   = "management.handle"

	MethodQuotaIdentifier = "quota.identifier"
	MethodQuotaDescribe   = "quota.describe"
	MethodQuotaFetch      = "quota.fetch"

	MethodHostStreamEmit  = "host.stream.emit"
	MethodHostStreamClose = "host.stream.close"
)

const (
	ErrorCodeCredentialQuota     = "credential_quota"
	ErrorCodeTransientRateLimit  = "transient_rate_limit"
	ErrorCodeRequestScoped       = "request_scoped"
	ErrorCodeTransientTransport  = "transient_transport"
	ErrorCodeModelNotFound       = "model_not_found"
	ErrorCodeNotImplemented      = "not_implemented"
)

// Envelope wraps every JSON RPC response across the C ABI boundary.
type Envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error carries a structured plugin failure across RPC envelopes and stream callbacks.
type Error struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Retryable         bool   `json:"retryable,omitempty"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	CredentialScoped  bool   `json:"credential_scoped,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *Error) IsCredentialScoped() bool {
	if e == nil {
		return false
	}
	return e.CredentialScoped || strings.EqualFold(strings.TrimSpace(e.Code), ErrorCodeCredentialQuota)
}

func NewError(code, message string, httpStatus ...int) *Error {
	status := 0
	if len(httpStatus) > 0 {
		status = httpStatus[0]
	}
	return &Error{
		Code:       code,
		Message:    message,
		HTTPStatus: status,
	}
}

func MarshalErrorEnvelope(err *Error) ([]byte, error) {
	if err == nil {
		err = NewError("plugin_error", "unknown error")
	}
	return json.Marshal(Envelope{OK: false, Error: err})
}
