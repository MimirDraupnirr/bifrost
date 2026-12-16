package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Remise en seed (issue #27) : un client chargé (Docker, petite machine) coupe
// parfois la connexion au milieu d'un lot. La release est alors publiée mais
// plus seedée : on réessaie, et la page sait la remettre plus tard.

// seedRetryDelays : attentes entre deux essais sur erreur réseau.
var seedRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}

// addWithRetry : tc.Add, réessayé sur erreur réseau seulement. Un refus du
// client (« Fails. », 403…) remonte tout de suite. Un torrent déjà présent
// (réponse perdue après l'ajout) compte comme une réussite.
func addWithRetry(ctx context.Context, tc torrentClient, raw []byte, savePath string, skipCheck bool, label string) error {
	for attempt := 0; ; attempt++ {
		err := tc.Add(ctx, raw, savePath, skipCheck, label)
		if err == nil || inClient(ctx, tc, raw) {
			return nil
		}
		var netErr *url.Error
		if !errors.As(err, &netErr) || attempt >= len(seedRetryDelays) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(seedRetryDelays[attempt]):
		}
	}
}

// inClient : le client a-t-il déjà ce torrent ? Une liste illisible vaut non.
func inClient(ctx context.Context, tc torrentClient, raw []byte) bool {
	t, err := parseTorrent(raw)
	if err != nil {
		return false
	}
	list, err := tc.List(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(c ClientTorrent) bool { return strings.EqualFold(c.Hash, t.InfoHash) })
}

// reseed : remet au client une release publiée dont l'ajout a échoué, depuis
// le .torrent gardé dans le dossier de sortie.
func (s *server) reseed(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "chemin requis"})
		return
	}
	s.mu.Lock()
	cfg, outDir, remote := s.cfg.Client, s.cfg.OutDir, s.cfg.Source == "ssh"
	s.mu.Unlock()
	name, savePath := filepath.Base(in.Path), filepath.Dir(in.Path)
	if remote {
		name, savePath = path.Base(in.Path), pathDir(in.Path)
	}
	raw, err := os.ReadFile(filepath.Join(outDir, sanitize(name)+".torrent"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ".torrent absent du dossier de sortie : télécharge-le depuis la page de la release"})
		return
	}
	tc, err := newTorrentClient(cfg)
	if err != nil {
		fail(w, err)
		return
	}
	if tc == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "aucun client torrent configuré"})
		return
	}
	if err := addWithRetry(r.Context(), tc, raw, savePath, cfg.SkipCheck, cfg.Label); err != nil {
		fail(w, err)
		return
	}
	s.markSeeded(in.Path)
	writeJSON(w, http.StatusOK, map[string]string{"detail": seededDetail})
}

const seededDetail = "publié et remis en seed"

// markSeeded : la ligne du lot et l'historique ne proposent plus de recommencer.
func (s *server) markSeeded(p string) {
	s.mu.Lock()
	if s.batch != nil {
		for _, r := range s.batch.Rows {
			if r.Path == p {
				r.Detail = seededDetail
			}
		}
	}
	s.mu.Unlock()
	source := sourceName(s.source())
	if prev := s.hist.lastFor(source, p, 0); prev != nil {
		e := *prev
		e.Kind, e.Detail, e.At = evPublish, seededDetail, time.Time{}
		s.hist.record(e)
	}
}
