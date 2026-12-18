package domain

// SlackNames is what Slack's directory called a channel or a person by id, the
// last time cappy read it — a rendering aid and never custody. A capture keeps
// the id, which is permanent; a name is not, so it is looked up when a
// conversation is drawn and never written beside the bytes.
//
// The zero value knows nobody, which is every id drawn alone.
type SlackNames struct {
	Channels map[string]string `json:"channels,omitempty"`
	Users    map[string]string `json:"users,omitempty"`
}

// Channel is "#name (C…)" where the directory named id, and id alone where it
// did not: an unknown channel is never blank and never guessed.
func (n SlackNames) Channel(id string) string {
	if name := n.Channels[id]; name != "" && id != "" {
		return "#" + name + " (" + id + ")"
	}
	return id
}

// User is "Name (U…)" where the directory named id, and false where it did
// not, so a caller keeps whatever the capture itself said.
func (n SlackNames) User(id string) (string, bool) {
	if name := n.Users[id]; name != "" && id != "" {
		return name + " (" + id + ")", true
	}
	return "", false
}
