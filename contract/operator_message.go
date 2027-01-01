package contract

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// OperatorMessage, read beside State Present alone, tells the user one thing about a resource that works, and stands until an observe answers without it.
type OperatorMessage struct {
	Title   string       `json:"title"`
	Text    string       `json:"text"`
	Link    *MessageLink `json:"link,omitempty"`
	WhoActs MessageActor `json:"whoActs"`
}

// MessageLink is where the user looks or acts, with the words the link shows.
type MessageLink struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

type MessageActor string

const (
	MitstackActs MessageActor = "mitstack"
	UserActs     MessageActor = "user"
)

// Check refuses a message its user could not read or follow, naming the field and never its value, which may hold a secret.
func (m OperatorMessage) Check() error {
	switch {
	case strings.TrimSpace(m.Title) == "":
		return errors.New("title is blank, and must say in one line what is going on")
	case strings.TrimSpace(m.Text) == "":
		return errors.New("text is blank, and must say what it means for the user and what happens next")
	case m.WhoActs != MitstackActs && m.WhoActs != UserActs:
		return fmt.Errorf("whoActs is neither %q nor %q", MitstackActs, UserActs)
	case m.Link == nil:
		return nil
	case strings.TrimSpace(m.Link.Label) == "":
		return errors.New("link.label is blank, and must hold the words the link shows")
	}
	u, err := url.Parse(m.Link.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("link.url is not an https address with a host and no sign-in")
	}
	return nil
}
