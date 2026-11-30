package claude

import "encoding/json"

const maxFrame = 32 * 1024 * 1024

type Raw map[string]json.RawMessage

func Decode(b []byte) Raw {
	var r Raw
	if json.Unmarshal(b, &r) != nil || r == nil {
		return Raw{}
	}
	return r
}
func (r Raw) Str(k string) string       { var v string; _ = json.Unmarshal(r[k], &v); return v }
func (r Raw) Obj(k string) Raw          { return Decode(r[k]) }
func (r Raw) Bool(k string) bool        { var v bool; _ = json.Unmarshal(r[k], &v); return v }
func (r Raw) Int(k string) int64        { var v float64; _ = json.Unmarshal(r[k], &v); return int64(v) }
func (r Raw) Float(k string) float64    { var v float64; _ = json.Unmarshal(r[k], &v); return v }
func (r Raw) List(k string) []Raw       { var v []Raw; _ = json.Unmarshal(r[k], &v); return v }
func (r Raw) Strings(k string) []string { var v []string; _ = json.Unmarshal(r[k], &v); return v }
func (r Raw) JSON(k string) string {
	if b := r[k]; len(b) > 0 {
		return string(b)
	}
	return "null"
}

type Options struct {
	Cwd, SessionID, Resume, Model, Effort, PermissionMode, SystemPrompt string
	MaxBudget                                                           float64
	ForkSession                                                         bool
	ResumeAt                                                            string
	// Hooks registers host callbacks before any tools can run.
	Hooks map[string]any
}
type Model struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	Description string   `json:"description,omitempty"`
	Efforts     []string `json:"efforts"`
	IsDefault   bool     `json:"isDefault"`
}
type Status struct {
	Installed   bool     `json:"installed"`
	LoggedIn    bool     `json:"loggedIn"`
	Version     string   `json:"version,omitempty"`
	Account     string   `json:"account,omitempty"`
	Models      []Model  `json:"models"`
	Permissions []string `json:"permissions"`
	Error       string   `json:"error,omitempty"`
}
