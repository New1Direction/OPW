package wire

import "errors"

// Usage is required for successful v2 answers. Missing or inconsistent counters are never estimated.
type Usage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Cached     int64 `json:"cached_tokens"`
}

func (u Usage) Validate() error {
	if u.Prompt < 1 || u.Prompt > 131072 || u.Completion < 1 || u.Completion > 4096 || u.Cached < 0 || u.Cached > u.Prompt {
		return errors.New("invalid token counters")
	}
	return nil
}
