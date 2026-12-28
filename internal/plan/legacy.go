package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// These two v1.0/v1.1 wire formats are input-only. They are normalized on
// import, on API input and on restart, before the scheduler sees a task.
func (a *Action) UnmarshalJSON(data []byte) error {
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	switch tag.Type {
	case "backup":
		var old struct {
			Type   string `json:"type"`
			Backup *struct {
				Server    string `json:"server"`
				SecretRef string `json:"secretRef"`
				MaxMB     int    `json:"maxMB"`
				Keep      int    `json:"keep"`
			} `json:"backup"`
		}
		if d.Decode(&old) != nil || old.Backup == nil {
			return errors.New("旧版备份任务配置不完整")
		}
		b := old.Backup
		root := strings.TrimRight(strings.TrimSpace(b.Server), "/")
		*a = Action{Type: "http",
			Request: &Request{Method: "GET", URL: root + "/api/backup", TLS: "standard", Expect: "200"},
			Auth:    &Auth{Type: "bitwarden-go", SecretRef: b.SecretRef},
			Output:  &Output{Type: "archive", MaxMB: b.MaxMB, Keep: b.Keep}}
	case "download":
		var old struct {
			Type    string `json:"type"`
			Request *struct {
				Request
				SaveAs      string `json:"saveAs"`
				MaxMB       int    `json:"maxMB"`
				SHA256      string `json:"sha256"`
				Replace     bool   `json:"replace"`
				Connections int    `json:"connections"`
				ChunkMB     int    `json:"chunkMB"`
				PartRetries int    `json:"partRetries"`
				Resume      bool   `json:"resume"`
			} `json:"request"`
		}
		if d.Decode(&old) != nil || old.Request == nil {
			return errors.New("旧版下载任务配置不完整")
		}
		r := old.Request
		*a = Action{Type: "http", Request: &r.Request, Output: &Output{Type: "file", SaveAs: r.SaveAs, MaxMB: r.MaxMB,
			SHA256: r.SHA256, Replace: r.Replace, Connections: r.Connections, ChunkMB: r.ChunkMB, PartRetries: r.PartRetries, Resume: r.Resume}}
	default:
		type wire Action
		var raw wire
		if err := d.Decode(&raw); err != nil {
			return err
		}
		*a = Action(raw)
	}
	return nil
}
