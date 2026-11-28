package transcript

import (
	"bytes"
	"encoding/json"
	"os"

	"github.com/Ady-JK/paladin/core/internal/media"
)

// ImageReference is small enough to index without retaining image bytes or a
// turn's output. Reference keeps the original hash for content validation.
type ImageReference struct {
	Index     int          `json:"index"`
	Role      string       `json:"role"`
	Path      string       `json:"path"`
	Name      string       `json:"name,omitempty"`
	Hidden    bool         `json:"hidden,omitempty"`
	Reference *media.Image `json:"reference"`
}

func (index *pageIndex) recordReferences(entry *pageEntry, message Message, at int) {
	if message.Role == RoleTool && message.Name != nil {
		if *message.Name == "shell" {
			var summary struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			}
			err := json.Unmarshal([]byte(message.Content), &summary)
			entry.Pending = entry.Pending || err != nil || summary.Status == "running" || summary.Status == "unknown" || summary.Error == "interrupted before it finished"
		}
		if !message.IsError {
			if path := GeneratedImagePath(*message.Name, message.Content); path != "" {
				index.Generated = append(index.Generated, path)
			}
		}
	}
	hidden := message.Replay || !message.Visible()
	if message.Image != nil {
		index.Images = append(index.Images, ImageReference{Index: at, Role: string(message.Role), Path: message.Image.Path, Hidden: hidden, Reference: message.Image})
	}
	for _, attachment := range message.Attachments {
		if attachment.Image != nil {
			index.Images = append(index.Images, ImageReference{Index: at, Role: string(message.Role), Path: attachment.Image.Path, Name: attachment.Name, Hidden: hidden, Reference: attachment.Image})
		}
	}
}

// GeneratedImagePath recognizes a successful Codex image-generation result.
func GeneratedImagePath(name, result string) string {
	if name != "image_generation" {
		return ""
	}
	var out map[string]any
	if json.Unmarshal([]byte(result), &out) != nil || out["status"] != "completed" || out["error"] != nil {
		return ""
	}
	path, _ := out["saved_path"].(string)
	return path
}

func readPageTurn(dir string, file *os.File, entry pageEntry) (Turn, error) {
	data := make([]byte, entry.Length)
	if _, err := file.ReadAt(data, entry.Offset); err != nil {
		return Turn{}, err
	}
	if onPageDecode != nil {
		onPageDecode(dir, entry.Offset, entry.Length)
	}
	msgs, stats, err := decodeLine(bytes.TrimSpace(data))
	return Turn{Messages: msgs, Stats: stats}, err
}

// RepairCandidates avoids a full history decode merely to look for a Codex
// shell result whose outcome may have arrived while Paladin was closed.
func (s *Session) RepairCandidates() ([]Message, error) {
	f, index, err := s.indexedFile()
	if err != nil || f == nil {
		return nil, err
	}
	defer f.Close()
	var messages []Message
	for _, entry := range index.Entries {
		if !entry.Pending {
			continue
		}
		turn, err := readPageTurn(s.Dir, f, entry)
		if err != nil {
			return nil, err
		}
		for _, message := range turn.Messages {
			if message.Role == RoleTool && message.Name != nil && *message.Name == "shell" {
				messages = append(messages, message)
			}
		}
	}
	return messages, nil
}

func (s *Session) GeneratedImage(path string) (bool, error) {
	f, index, err := s.indexedFile()
	if err != nil || f == nil {
		return false, err
	}
	defer f.Close()
	for _, saved := range index.Generated {
		if saved == path {
			return true, nil
		}
	}
	return false, nil
}

// RecordedImage includes references in replayed or otherwise hidden context.
// Visibility changes the image list, not authorization to read a recorded file.
func (s *Session) RecordedImage(path string) (*media.Image, error) {
	f, index, err := s.indexedFile()
	if err != nil || f == nil {
		return nil, err
	}
	defer f.Close()
	for _, image := range index.Images {
		if image.Path == path && image.Reference != nil {
			return image.Reference, nil
		}
	}
	return nil, nil
}

// ImageReferences is the image-only projection, including the newest user
// position, without loading the messages surrounding those references.
func (s *Session) ImageReferences(visibleBefore int) (int, []ImageReference, error) {
	f, index, err := s.indexedFile()
	if err != nil || f == nil {
		return -1, nil, err
	}
	defer f.Close()
	cut := index.Messages
	if visibleBefore >= 0 && visibleBefore < cut {
		cut = visibleBefore
	}
	latest := -1
	for _, entry := range index.Entries {
		for _, at := range entry.Users {
			if entry.Message+at < cut {
				latest = entry.Message + at
			}
		}
	}
	var images []ImageReference
	for _, image := range index.Images {
		if image.Index < cut && !image.Hidden {
			images = append(images, image)
		}
	}
	return latest, images, nil
}
