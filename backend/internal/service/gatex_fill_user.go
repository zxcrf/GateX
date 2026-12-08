package service

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// GateX: a Chat Completions request without a user message gets an empty one
// when its account asks for it (extra gatex_fill_missing_user, set from the
// provider form).
//
// The chat templates of Qwen 3.5 and later refuse a conversation with no user
// turn ("No user query found in messages.", a 400 from vLLM and SiliconFlow),
// and clients send exactly that: a Dify LLM node with only a system prompt.
// With an empty user turn the same request is answered as before.
//
// The empty message goes right after the leading system / developer messages,
// so an assistant prefill or a tool turn keeps its place after it. A request
// that has a user message, or no messages array, is sent unchanged. Off unless
// the account asks: some vendors refuse an empty content, and an upstream that
// takes a system-only conversation needs nothing.

// AccountExtraFillMissingUser is the account extra key of the switch, written by
// gatex/providers.
const AccountExtraFillMissingUser = "gatex_fill_missing_user"

const gatexEmptyUserMessage = `{"role":"user","content":""}`

// gatexFillMissingUser returns body with an empty user message added when the
// account asks for it and the messages have none; otherwise body itself.
func gatexFillMissingUser(account *Account, body []byte) []byte {
	if account == nil || !account.getExtraBool(AccountExtraFillMissingUser) {
		return body
	}
	return fillMissingUserMessage(body)
}

func fillMissingUserMessage(body []byte) []byte {
	msgs := gjson.GetBytes(body, "messages")
	if !msgs.IsArray() {
		return body
	}
	items := msgs.Array()
	if len(items) == 0 {
		return body
	}
	at := len(items)
	for i, m := range items {
		role := m.Get("role").String()
		if role == "user" {
			return body
		}
		if at == len(items) && role != "system" && role != "developer" {
			at = i
		}
	}
	raws := make([]string, 0, len(items)+1)
	for i, m := range items {
		if i == at {
			raws = append(raws, gatexEmptyUserMessage)
		}
		raws = append(raws, m.Raw)
	}
	if at == len(items) {
		raws = append(raws, gatexEmptyUserMessage)
	}
	out, err := sjson.SetRawBytes(body, "messages", []byte("["+strings.Join(raws, ",")+"]"))
	if err != nil {
		return body
	}
	return out
}
