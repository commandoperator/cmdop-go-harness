package openai

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	agent "github.com/commandoperator/cmdop-go-agent"
	"github.com/commandoperator/cmdop-go-agent/internal/providerio"
)

// Validate raw protocol fields rather than relying on a typed SDK iterator
// that may normalize missing fields or accept EOF as a completed response.
type responsePart struct {
	Type        string            `json:"type"`
	Text        string            `json:"text"`
	Annotations []json.RawMessage `json:"annotations"`
}
type responseCaller struct {
	Type string `json:"type"`
}
type responseItem struct {
	ID               string            `json:"id"`
	Type             string            `json:"type"`
	Status           string            `json:"status"`
	Role             string            `json:"role"`
	Phase            string            `json:"phase"`
	Content          []responsePart    `json:"content"`
	CallID           string            `json:"call_id"`
	Name             string            `json:"name"`
	Arguments        *string           `json:"arguments"`
	Async            bool              `json:"async"`
	Namespace        string            `json:"namespace"`
	Caller           *responseCaller   `json:"caller"`
	EncryptedContent string            `json:"encrypted_content"`
	Summary          []json.RawMessage `json:"summary"`
	raw              json.RawMessage
}

func (it *responseItem) UnmarshalJSON(data []byte) error {
	type alias responseItem
	var v alias
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*it = responseItem(v)
	it.raw = append(json.RawMessage(nil), data...)
	return nil
}

type responseUsage struct {
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
	Total  *int64 `json:"total_tokens"`
}
type responseSnapshot struct {
	ID         string          `json:"id"`
	Status     string          `json:"status"`
	Output     []responseItem  `json:"output"`
	Error      json.RawMessage `json:"error"`
	Incomplete json.RawMessage `json:"incomplete_details"`
	Usage      *responseUsage  `json:"usage"`
}
type responseEvent struct {
	Type         string            `json:"type"`
	Sequence     *int64            `json:"sequence_number"`
	Response     *responseSnapshot `json:"response"`
	Item         *responseItem     `json:"item"`
	Part         *responsePart     `json:"part"`
	Index        *int              `json:"output_index"`
	ContentIndex *int              `json:"content_index"`
	ItemID       string            `json:"item_id"`
	Delta        *string           `json:"delta"`
	Text         *string           `json:"text"`
	Arguments    *string           `json:"arguments"`
}
type partProgress struct {
	text           strings.Builder
	textDone, done bool
}
type itemProgress struct {
	start          responseItem
	parts          []*partProgress
	args           strings.Builder
	argsDone, done bool
	final          *responseItem
}
type responseProgress struct {
	id               string
	lastSeq          int64
	items            []*itemProgress
	itemIDs, callIDs map[string]bool
	seenTool         bool
	textBytes        int
	native           bool
}

const maxResponseItems = 256
const maxResponseParts = 256

func (a *responseProgress) lookup(e responseEvent) (*itemProgress, error) {
	if e.Index == nil || *e.Index < 0 || *e.Index >= len(a.items) {
		return nil, ErrProtocol
	}
	it := a.items[*e.Index]
	if it.done || e.ItemID != it.start.ID {
		return nil, ErrProtocol
	}
	return it, nil
}
func (a *responseProgress) part(e responseEvent) (*partProgress, error) {
	it, err := a.lookup(e)
	if err != nil || it.start.Type != "message" || e.ContentIndex == nil || *e.ContentIndex < 0 || *e.ContentIndex >= len(it.parts) {
		return nil, ErrProtocol
	}
	p := it.parts[*e.ContentIndex]
	if p.done {
		return nil, ErrProtocol
	}
	return p, nil
}
func (a *responseProgress) emitText(p *partProgress, s string, emit func(string) error) error {
	if len(s) > maxTextBytes-a.textBytes {
		return ErrLimit
	}
	a.textBytes += len(s)
	p.text.WriteString(s)
	if s != "" && emit != nil {
		return emit(s)
	}
	return nil
}
func supportedItem(it responseItem, native bool) error {
	switch it.Type {
	case "message":
		if it.Role != "assistant" || (it.Phase != "" && (!native || (it.Phase != "commentary" && it.Phase != "final_answer"))) {
			return ErrUnsupported
		}
	case "function_call":
		if it.Async || it.Namespace != "" || (it.Caller != nil && it.Caller.Type != "direct") {
			return ErrUnsupported
		}
	case "reasoning":
		if !native || len(it.Summary) != 0 || len(it.Content) != 0 {
			return ErrUnsupported
		}
	default:
		return ErrUnsupported
	}
	return nil
}
func (a *responseProgress) checkItem(it *itemProgress, final responseItem) error {
	if err := supportedItem(final, a.native); err != nil {
		return err
	}
	if final.ID != it.start.ID || final.Type != it.start.Type || (final.Status != "completed" && !(a.native && final.Type == "reasoning" && final.Status == "")) {
		return ErrProtocol
	}
	switch final.Type {
	case "reasoning":
		if !validReasoningFinal(final) {
			return ErrProtocol
		}
	case "message":
		if it.start.Phase != "" && final.Phase != it.start.Phase {
			return ErrProtocol
		}
		if len(final.Content) == 0 || len(final.Content) != len(it.parts) {
			return ErrProtocol
		}
		for i, p := range it.parts {
			f := final.Content[i]
			if f.Type != "output_text" || len(f.Annotations) != 0 {
				return ErrUnsupported
			}
			if !p.done || p.text.String() != f.Text {
				return ErrProtocol
			}
		}
	case "function_call":
		if final.CallID != it.start.CallID || final.Name != it.start.Name || !it.argsDone || final.Arguments == nil || *final.Arguments != it.args.String() {
			return ErrProtocol
		}
	}
	return nil
}
func (a *responseProgress) add(e responseEvent, emit func(string) error) (bool, error) {
	switch e.Type {
	case "error", "response.failed":
		return false, ErrRemote
	case "response.incomplete", "response.cancelled":
		return false, ErrIncomplete
	}
	if e.Sequence == nil || *e.Sequence < 0 || (a.id != "" && *e.Sequence <= a.lastSeq) {
		return false, ErrProtocol
	}
	a.lastSeq = *e.Sequence
	if e.Type == "response.created" {
		if a.id != "" || e.Response == nil || e.Response.ID == "" || len(e.Response.ID) > 256 || len(e.Response.Output) != 0 || present(e.Response.Error) || present(e.Response.Incomplete) {
			return false, ErrProtocol
		}
		if e.Response.Status != "in_progress" && e.Response.Status != "queued" {
			return false, ErrProtocol
		}
		a.id = e.Response.ID
		return false, nil
	}
	if a.id == "" {
		return false, ErrProtocol
	}
	switch e.Type {
	case "response.in_progress":
		if e.Response == nil || e.Response.ID != a.id || e.Response.Status != "in_progress" || len(e.Response.Output) != 0 || present(e.Response.Error) || present(e.Response.Incomplete) {
			return false, ErrProtocol
		}
	case "response.output_item.added":
		if e.Index == nil || *e.Index != len(a.items) || e.Item == nil {
			return false, ErrProtocol
		}
		if len(a.items) >= maxResponseItems {
			return false, ErrLimit
		}
		it := *e.Item
		if err := supportedItem(it, a.native); err != nil {
			return false, err
		}
		if it.ID == "" || len(it.ID) > 256 || a.itemIDs[it.ID] || (it.Status != "in_progress" && !(a.native && it.Type == "reasoning" && it.Status == "")) {
			return false, ErrProtocol
		}
		if len(a.items) > 0 && !a.items[len(a.items)-1].done {
			return false, ErrUnsupported
		}
		if it.Type == "message" {
			if a.seenTool || len(it.Content) != 0 {
				return false, ErrUnsupported
			}
		} else if it.Type == "function_call" {
			if strings.TrimSpace(it.CallID) == "" || len(it.CallID) > 256 || strings.TrimSpace(it.Name) == "" || len(it.Name) > 64 || a.callIDs[it.CallID] || it.Arguments == nil || *it.Arguments != "" {
				return false, ErrProtocol
			}
			if len(a.callIDs) >= maxCalls {
				return false, ErrLimit
			}
			a.callIDs[it.CallID] = true
			a.seenTool = true
		}
		a.itemIDs[it.ID] = true
		a.items = append(a.items, &itemProgress{start: it})
	case "response.content_part.added":
		it, err := a.lookup(e)
		if err != nil || it.start.Type != "message" || e.ContentIndex == nil || *e.ContentIndex != len(it.parts) || e.Part == nil {
			return false, ErrProtocol
		}
		if len(it.parts) >= maxResponseParts {
			return false, ErrLimit
		}
		if e.Part.Type != "output_text" || len(e.Part.Annotations) != 0 {
			return false, ErrUnsupported
		}
		if len(it.parts) > 0 && !it.parts[len(it.parts)-1].done {
			return false, ErrProtocol
		}
		p := &partProgress{}
		it.parts = append(it.parts, p)
		return false, a.emitText(p, e.Part.Text, emit)
	case "response.output_text.delta":
		p, err := a.part(e)
		if err != nil || e.Delta == nil || p.textDone {
			return false, ErrProtocol
		}
		return false, a.emitText(p, *e.Delta, emit)
	case "response.output_text.done":
		p, err := a.part(e)
		if err != nil || e.Text == nil || p.textDone || *e.Text != p.text.String() {
			return false, ErrProtocol
		}
		p.textDone = true
	case "response.content_part.done":
		p, err := a.part(e)
		if err != nil || !p.textDone || e.Part == nil {
			return false, ErrProtocol
		}
		if e.Part.Type != "output_text" || len(e.Part.Annotations) != 0 {
			return false, ErrUnsupported
		}
		if e.Part.Text != p.text.String() {
			return false, ErrProtocol
		}
		p.done = true
	case "response.function_call_arguments.delta":
		it, err := a.lookup(e)
		if err != nil || it.start.Type != "function_call" || it.argsDone || e.Delta == nil {
			return false, ErrProtocol
		}
		if len(*e.Delta) > maxArguments-it.args.Len() {
			return false, ErrLimit
		}
		it.args.WriteString(*e.Delta)
	case "response.function_call_arguments.done":
		it, err := a.lookup(e)
		if err != nil || it.start.Type != "function_call" || it.argsDone || e.Arguments == nil || *e.Arguments != it.args.String() || !responseObject(*e.Arguments) {
			return false, ErrProtocol
		}
		it.argsDone = true
	case "response.output_item.done":
		if e.Index == nil || *e.Index < 0 || *e.Index >= len(a.items) || e.Item == nil {
			return false, ErrProtocol
		}
		it := a.items[*e.Index]
		if it.done {
			return false, ErrProtocol
		}
		if err := a.checkItem(it, *e.Item); err != nil {
			return false, err
		}
		it.done = true
		if a.native {
			it.final = e.Item
		}
	case "response.completed":
		if e.Response == nil || e.Response.ID != a.id {
			return false, ErrProtocol
		}
		if e.Response.Status != "completed" || present(e.Response.Error) || present(e.Response.Incomplete) {
			return false, ErrIncomplete
		}
		if len(e.Response.Output) != len(a.items) {
			return false, ErrProtocol
		}
		for i, it := range a.items {
			if !it.done {
				return false, ErrIncomplete
			}
			if err := a.checkItem(it, e.Response.Output[i]); err != nil {
				return false, err
			}
			if a.native && (it.final == nil || !sameJSON(it.final.raw, e.Response.Output[i].raw)) {
				return false, ErrProtocol
			}
		}
		return true, nil
	default:
		// New output modes must be represented before replay is safe.
		return false, ErrUnsupported
	}
	return false, nil
}
func (a *responseProgress) result(u *responseUsage) (agent.ModelResponse, error) {
	var r agent.ModelResponse
	var text strings.Builder
	for _, it := range a.items {
		if it.start.Type == "message" {
			for _, p := range it.parts {
				text.WriteString(p.text.String())
			}
		} else if it.start.Type == "function_call" {
			r.ToolCalls = append(r.ToolCalls, agent.ToolCall{ID: it.start.CallID, Name: it.start.Name, Arguments: it.args.String()})
		}
	}
	r.Text = text.String()
	if len(r.ToolCalls) == 0 && strings.TrimSpace(r.Text) == "" {
		return agent.ModelResponse{}, ErrIncomplete
	}
	if u != nil {
		for _, v := range []*int64{u.Input, u.Output, u.Total} {
			if v != nil && *v < 0 {
				return agent.ModelResponse{}, ErrProtocol
			}
		}
		if u.Input != nil && u.Output != nil && u.Total != nil {
			r.Usage = &agent.Usage{InputTokens: *u.Input, OutputTokens: *u.Output, TotalTokens: *u.Total}
		}
	}
	return r, nil
}
func readResponses(ctx context.Context, body io.Reader, emit func(string) error) (agent.ModelResponse, error) {
	return readResponsesNative(ctx, body, emit, nil)
}
func readResponsesNative(ctx context.Context, body io.Reader, emit func(string) error, native *nativeContext) (agent.ModelResponse, error) {
	a := responseProgress{itemIDs: map[string]bool{}, callIDs: map[string]bool{}, native: native != nil}
	r := &io.LimitedReader{R: body, N: maxWireBytes + 1}
	d := providerio.Decoder(r)
	defer d.Close()
	for d.Next() {
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		f := d.Event()
		if r.N <= 0 || len(f.Data) > maxEventBytes {
			return agent.ModelResponse{}, ErrLimit
		}
		if f.Type == "error" {
			return agent.ModelResponse{}, ErrRemote
		}
		if len(f.Data) == 0 {
			continue
		}
		var e responseEvent
		if json.Unmarshal(f.Data, &e) != nil || e.Type == "" || (f.Type != "" && f.Type != e.Type) {
			return agent.ModelResponse{}, ErrProtocol
		}
		done, err := a.add(e, emit)
		if err != nil {
			return agent.ModelResponse{}, err
		}
		if err := ctx.Err(); err != nil {
			return agent.ModelResponse{}, err
		}
		if done {
			res, err := a.result(e.Response.Usage)
			if err != nil {
				return agent.ModelResponse{}, err
			}
			res.Native, err = makeNative(native, e.Response.Output)
			if err != nil {
				return agent.ModelResponse{}, err
			}
			return res, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return agent.ModelResponse{}, err
	}
	if r.N <= 0 {
		return agent.ModelResponse{}, ErrLimit
	}
	if d.Err() != nil {
		return agent.ModelResponse{}, ErrTransport
	}
	return agent.ModelResponse{}, ErrIncomplete
}
