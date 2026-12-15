package kittest

// questionName reads the name a DNS query asks for, so the lookup trap notes it.

import (
	"strings"
	"testing"
)

func query(qdcount byte, question ...byte) []byte {
	header := []byte{0x12, 0x34, 0x01, 0x00, 0x00, qdcount, 0, 0, 0, 0, 0, 0}
	return append(header, question...)
}

func labels(names ...string) []byte {
	var out []byte
	for _, name := range names {
		out = append(out, byte(len(name)))
		out = append(out, name...)
	}
	return append(out, 0, 0, 1, 0, 1)
}

func TestQuestionName_ReadsTheNameAQueryAsksFor(t *testing.T) {
	got, err := questionName(query(1, labels("api", "example", "com")...))

	if err != nil || got != "api.example.com" {
		t.Errorf("questionName = %q, %v; want api.example.com", got, err)
	}
}

func TestQuestionName_RefusesAQueryItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query []byte
	}{
		{"a header cut short", []byte{0x12, 0x34, 0x01}},
		{"no question", query(0, labels("api")...)},
		{"a label longer than the query", query(1, 9, 'a', 'p', 'i')},
		{"a name with no end", query(1, 3, 'a', 'p', 'i')},
		{"a compressed name, which no query carries", query(1, 0xc0, 0x0c)},
		{"a label longer than 63", query(1, append([]byte{64}, strings.Repeat("a", 64)+"\x00"...)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := questionName(tc.query); err == nil {
				t.Errorf("questionName = %q, nil; want an error", got)
			}
		})
	}
}
