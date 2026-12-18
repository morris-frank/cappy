package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

const (
	// channelsPath and usersPath are the directory's two methods, needing
	// channels:read, groups:read and users:read. Neither result is custody: it
	// names ids for a reader, and the captures keep the ids (package doc).
	channelsPath = "/api/conversations.list"
	usersPath    = "/api/users.list"
	// joinedPath is the bot's own memberships, needing channels:read.
	joinedPath = "/api/users.conversations"
)

// Joined is every unarchived public channel the bot is a member of, by id:
// what the capture reads. Inviting the bot is the opt-in and removing it the
// opt-out, so the decision stays the inviter's and no list goes stale as
// channels come and go. Public only: the token holds no groups:history, so a
// private channel could be listed and never read.
func (c *Client) Joined(ctx context.Context) ([]string, error) {
	query := url.Values{}
	query.Set("types", "public_channel")
	query.Set("exclude_archived", "true")
	query.Set("limit", strconv.Itoa(pageSize))
	channels, err := c.getPagedOf(ctx, c.baseURL+joinedPath+"?"+query.Encode(), func(e envelope) []json.RawMessage { return e.Channels })
	if err != nil {
		return nil, fmt.Errorf("slack: list joined channels: %w", err)
	}
	ids := make([]string, 0, len(channels))
	for _, raw := range channels {
		var channel struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &channel); err != nil {
			return nil, fmt.Errorf("slack: decode channel: %w", err)
		}
		if channel.ID != "" {
			ids = append(ids, channel.ID)
		}
	}
	return ids, nil
}

// Directory reads every channel and person the bot can see, by id, both
// listings paged to their end. Archived channels are included, because a
// capture from one still has to be drawn.
func (c *Client) Directory(ctx context.Context) (domain.SlackNames, error) {
	names := domain.SlackNames{Channels: map[string]string{}, Users: map[string]string{}}

	query := url.Values{}
	query.Set("types", "public_channel,private_channel")
	query.Set("limit", strconv.Itoa(pageSize))
	channels, err := c.getPagedOf(ctx, c.baseURL+channelsPath+"?"+query.Encode(), func(e envelope) []json.RawMessage { return e.Channels })
	if err != nil {
		return domain.SlackNames{}, fmt.Errorf("slack: list channels: %w", err)
	}
	for _, raw := range channels {
		var channel struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &channel); err != nil {
			return domain.SlackNames{}, fmt.Errorf("slack: decode channel: %w", err)
		}
		if channel.ID != "" && channel.Name != "" {
			names.Channels[channel.ID] = channel.Name
		}
	}

	query = url.Values{}
	query.Set("limit", strconv.Itoa(pageSize))
	members, err := c.getPagedOf(ctx, c.baseURL+usersPath+"?"+query.Encode(), func(e envelope) []json.RawMessage { return e.Members })
	if err != nil {
		return domain.SlackNames{}, fmt.Errorf("slack: list users: %w", err)
	}
	for _, raw := range members {
		var member struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			RealName string `json:"real_name"`
			Profile  struct {
				RealName    string `json:"real_name"`
				DisplayName string `json:"display_name"`
			} `json:"profile"`
		}
		if err := json.Unmarshal(raw, &member); err != nil {
			return domain.SlackNames{}, fmt.Errorf("slack: decode user: %w", err)
		}
		// A person's name before their handle: real_name is what they are
		// called, display_name what they chose, name the workspace's slug.
		for _, name := range []string{member.RealName, member.Profile.RealName, member.Profile.DisplayName, member.Name} {
			if name != "" && member.ID != "" {
				names.Users[member.ID] = name
				break
			}
		}
	}
	return names, nil
}
