package codex

import (
	"context"
	"strings"
)

// Model is one model Codex offers, as `model/list` reports it.
type Model struct {
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName"`
	Description   string   `json:"description,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	Efforts       []string `json:"efforts"`
	IsDefault     bool     `json:"isDefault"`
	// FastTier is the service tier that makes the model faster at the cost of
	// more of the plan (Codex's fast mode), empty when it has none.
	FastTier string `json:"fastTier,omitempty"`
	// FastNote is how Codex describes that tier.
	FastNote string `json:"fastNote,omitempty"`
}

// Models asks the app-server for its visible models.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	var res struct {
		Data []struct {
			ID               string `json:"id"`
			Model            string `json:"model"`
			DisplayName      string `json:"displayName"`
			Description      string `json:"description"`
			Hidden           bool   `json:"hidden"`
			IsDefault        bool   `json:"isDefault"`
			DefaultEffort    string `json:"defaultReasoningEffort"`
			SupportedEfforts []struct {
				Effort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
			ServiceTiers []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"serviceTiers"`
			SpeedTiers []string `json:"additionalSpeedTiers"`
		} `json:"data"`
	}
	if err := c.Call(ctx, "model/list", map[string]any{}, &res); err != nil {
		return nil, err
	}
	out := make([]Model, 0, len(res.Data))
	for _, d := range res.Data {
		if d.Hidden {
			continue
		}
		id := d.Model
		if id == "" {
			id = d.ID
		}
		efforts := make([]string, 0, len(d.SupportedEfforts))
		for _, e := range d.SupportedEfforts {
			efforts = append(efforts, e.Effort)
		}
		name := d.DisplayName
		if name == "" {
			name = id
		}
		m := Model{ID: id, DisplayName: name, Description: d.Description,
			DefaultEffort: d.DefaultEffort, Efforts: efforts, IsDefault: d.IsDefault}
		for _, t := range d.ServiceTiers {
			if strings.EqualFold(t.Name, "fast") || t.ID == "fast" || t.ID == "priority" {
				m.FastTier, m.FastNote = t.ID, t.Description
				break
			}
		}
		if m.FastTier == "" {
			// Older Codex lists only the names of the extra speeds.
			for _, t := range d.SpeedTiers {
				if t == "fast" {
					m.FastTier = t
				}
			}
		}
		out = append(out, m)
	}
	return out, nil
}
