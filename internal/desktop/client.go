// Package desktop reads only the two application fields used by Kiln.
package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
)

type Client struct {
	ID     string `json:"client_id"`
	Secret string `json:"client_secret"`
}

func Load(path string) (Client, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return Client{}, e
	}
	var cfg struct {
		Installed Client `json:"installed"`
	}
	if json.Unmarshal(b, &cfg) != nil || strings.TrimSpace(cfg.Installed.ID) == "" || strings.TrimSpace(cfg.Installed.Secret) == "" {
		return Client{}, errors.New("expected a Google Desktop app OAuth JSON file (installed.client_id and installed.client_secret)")
	}
	return cfg.Installed, nil
}
