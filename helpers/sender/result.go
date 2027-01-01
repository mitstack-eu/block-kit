package sender

import (
	"bytes"
	"encoding/json"

	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// textFields names the members of a JSON object that hold human-readable text, a nil entry naming a string and "*" every member.
type textFields map[string]textFields

var outcomeText = textFields{"error": nil, "statusDetail": nil, "findings": {"text": nil, "fix": nil},
	"unhealthy": {"cause": nil, "detail": nil}, "degraded": {"cause": nil, "detail": nil},
	"waitingOnPerson": {"action": nil}, "removing": {"waitsOn": nil}, "kept": {"reason": nil},
	"operatorMessage": {"title": nil, "text": nil, "link": {addressField: nil, "label": nil}}}

const addressField = "url"

// resultText leaves out every output, secret output, credential, own secret and lease, since the platform takes those as the handler wrote them and seals the secret ones.
var resultText = textFields{"error": nil, "statusDetail": nil, "lastError": nil, "replacesUnknown": nil,
	"resources": {"*": {"ensure": outcomeText, "observe": outcomeText, "delete": outcomeText}}}

// cutResult runs the one secret filter over a JSON result's text and returns body unchanged when it cuts nothing or is no JSON object.
func cutResult(body []byte, secrets []string) []byte {
	out, _ := cutText(body, resultText, secrets)
	return out
}

// cutText cuts secrets from the text that fields names in raw, an object or a list of them, and reports whether it cut any.
func cutText(raw json.RawMessage, fields textFields, secrets []string) (json.RawMessage, bool) {
	if fields == nil {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return raw, false
		}
		text, cuts := events.CutSecrets(text, secrets...)
		return encodeCut(raw, text, cuts > 0)
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var changed bool
		for i := range list {
			var cut bool
			list[i], cut = cutText(list[i], fields, secrets)
			changed = changed || cut
		}
		return encodeCut(raw, list, changed)
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return raw, false
	}
	var changed bool
	for name, value := range object {
		inner, ok := fields[name]
		if !ok {
			inner, ok = fields["*"]
		}
		if !ok {
			continue
		}
		var cut bool
		if name == addressField {
			object[name], cut = cutAddress(value, secrets)
		} else {
			object[name], cut = cutText(value, inner, secrets)
		}
		changed = changed || cut
	}
	return encodeCut(raw, object, changed)
}

// cutAddress cuts the known secrets alone, since cutting what only looks like one, as behind secret=, breaks a link that works.
func cutAddress(raw json.RawMessage, secrets []string) (json.RawMessage, bool) {
	var address string
	if json.Unmarshal(raw, &address) != nil {
		return raw, false
	}
	scrubbed := safe.Scrub(address, secrets...)
	return encodeCut(raw, scrubbed, scrubbed != address)
}

// encodeCut keeps raw when nothing was cut, and escapes no HTML so every member left alone keeps its characters.
func encodeCut(raw json.RawMessage, value any, changed bool) (json.RawMessage, bool) {
	if !changed {
		return raw, false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return raw, false
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), true
}
