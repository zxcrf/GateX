package externalsync

// Sync modes recorded in logs and echoed in responses.
const (
	ModeDelta = "delta"
	ModeFull  = "full"
)

// Item operations.
const (
	OpUpsert  = "upsert"
	OpDisable = "disable"
	OpDelete  = "delete"
)

// Entity kinds reported in FailedItem.Entity.
const (
	EntityTeam = "team"
	EntityUser = "user"
	EntityKey  = "key"
)

// Item-level error codes aligned with the external sync API specification (v1.2).
const (
	ErrCodeInvalidField      = "INVALID_FIELD"
	ErrCodeInvalidTeamCode   = "INVALID_TEAM_CODE"
	ErrCodeBadKeyFormat      = "BAD_KEY_FORMAT"
	ErrCodeKeyDecryptFailed  = "KEY_DECRYPT_FAILED"
	ErrCodeKeyOwnerConflict  = "KEY_OWNER_CONFLICT"
	ErrCodeKeyNotFound       = "KEY_NOT_FOUND"
	ErrCodeTeamNotFound      = "TEAM_NOT_FOUND"
	ErrCodeUserNotFound      = "USER_NOT_FOUND"
	ErrCodeTeamDepthExceeded = "TEAM_DEPTH_EXCEEDED"
	ErrCodeTeamDisabled      = "TEAM_DISABLED"
	ErrCodeMemberRemoved     = "MEMBER_REMOVED"
	ErrCodeInternal          = "INTERNAL_ERROR"
)

// InvalidRequestError represents a whole-request validation failure (HTTP 400).
type InvalidRequestError struct {
	Field   string
	Message string
}

func (e *InvalidRequestError) Error() string { return e.Message }

// SyncRequest is the request payload for POST /api/v1/external-sync.
type SyncRequest struct {
	Mode  string         `json:"mode"`
	Teams []TeamSyncItem `json:"teams"`
	Users []UserSyncItem `json:"users"`
	Keys  []KeySyncItem  `json:"keys"`
}

// TeamSyncItem describes one team upsert, disable, or delete operation.
type TeamSyncItem struct {
	Op         string `json:"op"`
	Code       string `json:"code"`
	Name       string `json:"name"`
	ParentCode string `json:"parent_code"`
	Status     string `json:"status"`
}

// UserSyncItem describes one user/member upsert, disable, or delete operation.
type UserSyncItem struct {
	Op          string `json:"op"`
	Account     string `json:"account"`
	DisplayName string `json:"display_name"`
	TeamCode    string `json:"team_code"`
	TeamName    string `json:"team_name"`
	Status      string `json:"status"`
}

// InlineUser is embedded in KeySyncItem for self-contained key creation.
type InlineUser struct {
	Account     string `json:"account"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
}

// InlineTeam is embedded in KeySyncItem for optional auto-team creation.
type InlineTeam struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	ParentCode string `json:"parent_code"`
	Status     string `json:"status"`
}

// KeySyncItem describes one API key upsert, disable, or delete operation.
// APIKey must always be an enc:v1: AES-256-GCM ciphertext.
type KeySyncItem struct {
	Op      string      `json:"op"`
	APIKey  string      `json:"api_key"`
	Name    string      `json:"name"`
	AppName *string     `json:"app_name"`
	Status  string      `json:"status"`
	User    *InlineUser `json:"user"`
	Team    *InlineTeam `json:"team"`
}

// SyncSummary holds batch-level counts.
type SyncSummary struct {
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}

// SucceededKeys holds compact natural keys of items that succeeded (keys are masked).
type SucceededKeys struct {
	Teams []string `json:"teams"`
	Users []string `json:"users"`
	Keys  []string `json:"keys"`
}

// FailedItem describes one item that failed within a valid batch.
type FailedItem struct {
	Entity       string `json:"entity"`
	Index        int    `json:"index"`
	ID           string `json:"id"`
	ErrorCode    string `json:"error_code"`
	ErrorMessage string `json:"error_message"`
}

// SyncResponse is the compact Plan B response data payload.
type SyncResponse struct {
	Source    string        `json:"source"`
	Mode      string        `json:"mode"`
	Summary   SyncSummary   `json:"summary"`
	Succeeded SucceededKeys `json:"succeeded"`
	Failed    []FailedItem  `json:"failed"`
	ElapsedMS int64         `json:"elapsed_ms"`
}
