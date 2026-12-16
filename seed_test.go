package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

type flakyClient struct {
	torrentClient
	errs  []error
	calls int
}

func (f *flakyClient) Add(context.Context, []byte, string, bool, string) error {
	f.calls++
	if f.calls <= len(f.errs) {
		return f.errs[f.calls-1]
	}
	return nil
}

func (f *flakyClient) List(context.Context) ([]ClientTorrent, error) { return nil, nil }

func TestAddWithRetry(t *testing.T) {
	old := seedRetryDelays
	seedRetryDelays = []time.Duration{0, 0}
	defer func() { seedRetryDelays = old }()
	reset := &url.Error{Op: "Post", URL: "http://127.0.0.1:8080", Err: errors.New("connection reset by peer")}
	refused := errors.New("qBittorrent a refusé le .torrent")

	for _, c := range []struct {
		errs  []error
		calls int
		ok    bool
	}{
		{[]error{reset, reset}, 3, true},
		{[]error{reset, reset, reset}, 3, false},
		{[]error{refused}, 1, false},
	} {
		f := &flakyClient{errs: c.errs}
		err := addWithRetry(context.Background(), f, nil, "/data", false, "")
		if f.calls != c.calls || (err == nil) != c.ok {
			t.Errorf("%v : %d essais, erreur %v", c.errs, f.calls, err)
		}
	}
}

func TestDecodeReplyNamesTheSender(t *testing.T) {
	var out []int
	err := decodeReply(nil, "qBittorrent", &out)
	if err == nil || !strings.Contains(err.Error(), "qBittorrent : réponse vide") {
		t.Fatalf("erreur : %v", err)
	}
}
