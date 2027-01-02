package domain

import "time"

// Call is one open funding call as a funder publishes it, normalised across
// sources. A zero time or empty string is unknown, never "none": RVO's open
// data carries no dates at all, and a BMFTR call may run until further notice.
type Call struct {
	ID        string    `json:"id"`
	Funder    string    `json:"funder"`
	Programme string    `json:"programme,omitempty"`
	Title     string    `json:"title"`
	Topic     string    `json:"topic"` // the published call text, tags stripped
	Opens     time.Time `json:"opens,omitzero"`
	Deadline  time.Time `json:"deadline,omitzero"` // the first stage's, where there are two
	Budget    string    `json:"budget,omitempty"`  // as published, currency first
	Action    string    `json:"action,omitempty"`  // type of action
	URL       string    `json:"url"`
}
