package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const pageIndexFile = "messages.index.json"

// This derived index contains offsets and row counts, never tool output or
// argument bodies. File identity, length and nanosecond mtime reject stale
// indexes after append, undo, mirror replacement or an external rewrite.
type pageIndex struct {
	Version   int              `json:"version"`
	FileID    string           `json:"fileId"`
	Size      int64            `json:"size"`
	Modified  int64            `json:"modified"`
	Messages  int              `json:"messages"`
	Rows      int              `json:"rows"`
	Tail      bool             `json:"tail,omitempty"`
	Entries   []pageEntry      `json:"entries"`
	Replies   []pageReply      `json:"replies,omitempty"`
	Images    []ImageReference `json:"images,omitempty"`
	Generated []string         `json:"generated,omitempty"`
}

type pageEntry struct {
	Offset  int64      `json:"offset"`
	Length  int64      `json:"length"`
	Message int        `json:"message"`
	Row     int        `json:"row"`
	Counts  []uint8    `json:"counts"`
	Users   []int      `json:"users,omitempty"`
	Calls   []string   `json:"calls,omitempty"`
	Stats   *TurnStats `json:"stats,omitempty"`
	Pending bool       `json:"pending,omitempty"`
}

type pageReply struct {
	Index   int     `json:"index"`
	Message Message `json:"message"`
}

// HistoryWindow holds complete physical turns covering a turn-aligned UI
// page. Offsets translate its local message/row positions back to the full
// transcript. Calls and Replies are only the cross-page rendering context.
type HistoryWindow struct {
	Turns         []Turn
	MessageOffset int
	RowOffset     int
	Start         int
	End           int
	Total         int
	Calls         []ToolCall
	Replies       []Message
	NextStats     *TurnStats
	NextStatsAt   int
}

// onPageDecode observes actual transcript decoding in the storage tests.
var onPageDecode func(dir string, offset, size int64)

func (m Message) HistoryRows() int {
	if m.Replay {
		return 0
	}
	if m.IsCompaction() || m.Role == RoleTool {
		return 1
	}
	n := 0
	if m.Role == RoleAssistant && strings.TrimSpace(m.Reasoning) != "" {
		n++
	}
	if m.Visible() {
		n++
	}
	return n
}

func pageSource(f *os.File, st os.FileInfo) (pageIndex, error) {
	id, err := pageFileID(f, st)
	return pageIndex{Version: 3, FileID: id, Size: st.Size(), Modified: st.ModTime().UnixNano()}, err
}

func (index *pageIndex) matches(source pageIndex) bool {
	return index.Version == source.Version && index.FileID == source.FileID && index.Size == source.Size && index.Modified == source.Modified
}

func readPageIndex(dir string, source pageIndex) (pageIndex, bool) {
	data, err := os.ReadFile(filepath.Join(dir, pageIndexFile))
	var index pageIndex
	if err != nil || json.Unmarshal(data, &index) != nil || !index.matches(source) {
		return pageIndex{}, false
	}
	message, row, end := 0, 0, int64(0)
	for _, entry := range index.Entries {
		if entry.Offset < end || entry.Length <= 0 || entry.Offset > index.Size-entry.Length || entry.Message != message || entry.Row != row {
			return pageIndex{}, false
		}
		for _, count := range entry.Counts {
			if count > 2 {
				return pageIndex{}, false
			}
			row += int(count)
		}
		for _, user := range entry.Users {
			if user < 0 || user >= len(entry.Counts) || entry.Counts[user] == 0 {
				return pageIndex{}, false
			}
		}
		message += len(entry.Counts)
		end = entry.Offset + entry.Length
	}
	return index, index.Messages == message && index.Rows == row
}

func savePageIndex(dir string, index pageIndex) {
	data, err := json.Marshal(index)
	if err == nil {
		err = atomicWrite(dir, pageIndexFile, data)
	}
	if err != nil {
		// The transcript is already durable. A derived-cache error must not
		// make a caller retry a committed turn and duplicate side effects.
		log.Printf("transcript: page index unavailable: %v", err)
	}
}

func (index *pageIndex) add(dir string, line []byte, offset int64, complete bool) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	if onPageDecode != nil {
		onPageDecode(dir, offset, int64(len(line)))
	}
	msgs, stats, err := decodeLine(trimmed)
	if err != nil {
		if complete {
			warnBadLine(dir, offset, err)
		}
		return
	}
	entry := pageEntry{Offset: offset, Length: int64(len(line)), Message: index.Messages, Row: index.Rows, Counts: make([]uint8, len(msgs))}
	entry.Stats = stats
	for at, message := range msgs {
		index.recordReferences(&entry, message, index.Messages+at)
		count := message.HistoryRows()
		entry.Counts[at] = uint8(count)
		index.Rows += count
		if message.Role == RoleUser && count > 0 {
			entry.Users = append(entry.Users, at)
		}
		if message.ToolCalls != nil {
			for _, call := range *message.ToolCalls {
				if call.ID != "" {
					entry.Calls = append(entry.Calls, call.ID)
				}
			}
		}
		// Codex's question replies can settle an older card on another page.
		// Keep that small annotation input, not the rest of its turn's output.
		if message.Role == RoleUser && strings.HasPrefix(strings.TrimSpace(message.Content), "<send_user_message_question_reply>") {
			index.Replies = append(index.Replies, pageReply{Index: index.Messages + at, Message: Message{Role: RoleUser, Content: message.Content}})
		}
	}
	index.Messages += len(msgs)
	index.Entries = append(index.Entries, entry)
}

func buildPageIndex(dir string, f *os.File, source pageIndex) (pageIndex, error) {
	index := pageIndex{Version: source.Version, FileID: source.FileID, Size: source.Size, Modified: source.Modified}
	reader := bufio.NewReaderSize(io.NewSectionReader(f, 0, source.Size), 64<<10)
	var offset int64
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return pageIndex{}, err
		}
		if len(line) > 0 {
			index.add(dir, line, offset, err == nil)
		}
		offset += int64(len(line))
		if err == io.EOF {
			index.Tail = len(line) > 0
			break
		}
	}
	savePageIndex(dir, index)
	return index, nil
}

// indexAppended updates only from the bytes just committed. Legacy transcripts
// without an index are migrated once on their first indexed read.
func indexAppended(dir string, f *os.File, before os.FileInfo, data []byte) {
	old, err := pageSource(f, before)
	if err != nil {
		log.Printf("transcript: page index identity: %v", err)
		return
	}
	index, ok := readPageIndex(dir, old)
	if !ok {
		if before.Size() != 0 {
			return
		}
		index = old
	}
	if index.Tail {
		return
	}
	st, err := f.Stat()
	if err != nil {
		log.Printf("transcript: page index stat: %v", err)
		return
	}
	source, err := pageSource(f, st)
	if err != nil {
		log.Printf("transcript: page index identity: %v", err)
		return
	}
	index.Size, index.Modified, index.FileID = source.Size, source.Modified, source.FileID
	offset := before.Size()
	for len(data) > 0 {
		at := bytes.IndexByte(data, '\n')
		if at < 0 {
			break
		}
		line := data[:at+1]
		index.add(dir, line, offset, true)
		offset += int64(len(line))
		data = data[at+1:]
	}
	savePageIndex(dir, index)
}

func (s *Session) replaceIndexed(data []byte) error {
	if err := atomicWrite(s.Dir, "messages.jsonl", data); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(s.Dir, "messages.jsonl"))
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	source, err := pageSource(f, st)
	if err != nil {
		return err
	}
	_, err = buildPageIndex(s.Dir, f, source)
	return err
}

// HistoryWindow seeks directly to the page's physical turns. It never asks
// the decoded-history cache for the whole conversation.
func (s *Session) HistoryWindow(limit, before, visibleBefore int) (HistoryWindow, error) {
	f, index, err := s.indexedFile()
	if err != nil {
		return HistoryWindow{}, err
	}
	if f == nil {
		return HistoryWindow{Turns: []Turn{}}, nil
	}
	defer f.Close()
	out, err := index.window(s.Dir, f, limit, before, visibleBefore)
	if err != nil {
		index, err = buildPageIndex(s.Dir, f, index)
		if err == nil {
			return index.window(s.Dir, f, limit, before, visibleBefore)
		}
	}
	return out, err
}

func (s *Session) indexedFile() (*os.File, pageIndex, error) {
	f, err := os.Open(filepath.Join(s.Dir, "messages.jsonl"))
	if os.IsNotExist(err) {
		return nil, pageIndex{}, nil
	}
	if err != nil {
		return nil, pageIndex{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, pageIndex{}, err
	}
	source, err := pageSource(f, st)
	if err != nil {
		_ = f.Close()
		return nil, pageIndex{}, err
	}
	index, ok := readPageIndex(s.Dir, source)
	if !ok {
		if index, err = buildPageIndex(s.Dir, f, source); err != nil {
			_ = f.Close()
			return nil, pageIndex{}, err
		}
	}
	return f, index, nil
}

func (index *pageIndex) window(dir string, f *os.File, limit, before, visibleBefore int) (HistoryWindow, error) {
	if limit <= 0 {
		limit = 120
	}
	total := index.Rows
	if visibleBefore >= 0 && visibleBefore < index.Messages {
		total = 0
		for _, entry := range index.Entries {
			for at, count := range entry.Counts {
				if entry.Message+at < visibleBefore {
					total += int(count)
				}
			}
		}
	}
	if before <= 0 || before > total {
		before = total
	}
	want, start := max(0, before-limit), 0
	for _, entry := range index.Entries {
		if entry.Row > want {
			break
		}
		userAt, row := 0, entry.Row
		for at, count := range entry.Counts {
			if row > want {
				break
			}
			if userAt < len(entry.Users) && entry.Users[userAt] == at {
				start = row
				userAt++
			}
			row += int(count)
		}
	}
	out := HistoryWindow{Start: start, End: before, Total: total, Turns: []Turn{}}
	if before == 0 {
		return out, nil
	}
	first := sort.Search(len(index.Entries), func(at int) bool {
		entry := index.Entries[at]
		end := entry.Row
		for _, count := range entry.Counts {
			end += int(count)
		}
		return end > start
	})
	if first == len(index.Entries) {
		return out, nil
	}
	out.MessageOffset, out.RowOffset = index.Entries[first].Message, index.Entries[first].Row
	decoded := map[int]Turn{}
	read := func(at int) (Turn, error) {
		if turn, ok := decoded[at]; ok {
			return turn, nil
		}
		entry := index.Entries[at]
		turn, err := readPageTurn(dir, f, entry)
		decoded[at] = turn
		return turn, err
	}
	wanted := map[string]bool{}
	last := first
	for at := first; at < len(index.Entries) && index.Entries[at].Row < before; at++ {
		turn, err := read(at)
		if err != nil {
			return HistoryWindow{}, fmt.Errorf("read indexed turn: %w", err)
		}
		out.Turns = append(out.Turns, turn)
		last = at
		for _, message := range turn.Messages {
			if message.Role == RoleTool && message.ToolCallID != nil {
				wanted[*message.ToolCallID] = true
			}
		}
	}
	for at := last + 1; at < len(index.Entries); at++ {
		entry := index.Entries[at]
		if entry.Stats != nil {
			out.NextStats, out.NextStatsAt = entry.Stats, entry.Message+len(entry.Counts)-1-out.MessageOffset
			break
		}
	}
	// Most pages contain their own calls. The offset index also locates the
	// rare legacy/cross-turn dependency, without decoding intervening turns.
	for at, entry := range index.Entries {
		if len(wanted) == 0 {
			break
		}
		if visibleBefore >= 0 && entry.Message >= visibleBefore {
			break
		}
		for _, id := range entry.Calls {
			if !wanted[id] {
				continue
			}
			turn, err := read(at)
			if err != nil {
				return HistoryWindow{}, err
			}
			for messageAt, message := range turn.Messages {
				if visibleBefore >= 0 && entry.Message+messageAt >= visibleBefore {
					break
				}
				if message.ToolCalls == nil {
					continue
				}
				for _, call := range *message.ToolCalls {
					if wanted[call.ID] {
						out.Calls = append(out.Calls, call)
						delete(wanted, call.ID)
					}
				}
			}
		}
	}
	// Harness annotations historically settle questions against the complete
	// conversation before a pending legacy revert hides its tail.
	for _, reply := range index.Replies {
		out.Replies = append(out.Replies, reply.Message)
	}
	return out, nil
}
