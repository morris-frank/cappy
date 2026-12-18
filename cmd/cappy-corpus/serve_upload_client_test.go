package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/cli"
)

// corpusCustody is a client of serve's create-only upload route, as one
// sends to it from another machine. Nothing in cappy-corpus sends there any
// more, so it lives beside the test.
type corpusCustody struct {
	base   string
	hosted hostedcustody.Client
}

// upload is serve's create-only upload route, as Get is its reads: one
// object, and for a capture its sidecar, the capture's bytes sent in parts of
// uploadPart. A conflict is exit 5 and a refusal hostedcustody.ErrRefused,
// each with the listener's own words.
func (c corpusCustody) upload(ctx context.Context, req uploadRequest) error {
	if req.Sidecar == nil {
		return c.send(ctx, req)
	}
	part := make([]byte, uploadPart)
	for {
		n, err := io.ReadFull(req.Body, part)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
		more := err == nil
		if err := c.send(ctx, uploadRequest{Key: req.Key, Sidecar: req.Sidecar, Body: bytes.NewReader(part[:n]), Offset: req.Offset, More: more}); err != nil || !more {
			return err
		}
		req.Offset += int64(n)
	}
}

// send is one request to the upload route.
func (c corpusCustody) send(ctx context.Context, req uploadRequest) error {
	err := c.hosted.Upload(ctx, func(ctx context.Context, base string) (*http.Request, error) {
		return newUpload(ctx, base, req)
	})
	if errors.Is(err, hostedcustody.ErrHeld) {
		return cli.NewExitError(exitConflict, err)
	}
	return err
}
