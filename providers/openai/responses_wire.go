package openai

import "encoding/json"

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
