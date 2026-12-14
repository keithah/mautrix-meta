package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// loginMetadata is the subset of user_login.metadata we need. Cookies
// are decoded with cookies.Cookies' own unmarshaller: the stored shape
// wraps the value map (and the login user agent), and a plain
// map[string]string cannot read it.
type loginMetadata struct {
	Platform string          `json:"platform"`
	Cookies  cookies.Cookies `json:"cookies"`
}

// loadCookiesFromDB reads the first Facebook login from a bridge SQLite DB
// (mautrix user_login table) and returns its cookies. Read-only.
func loadCookiesFromDB(dbPath string) (*cookies.Cookies, string, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, "", fmt.Errorf("db not readable: %w", err)
	}
	db, err := sql.Open("sqlite3", "file:"+dbPath+"?mode=ro&_txlock=immediate")
	if err != nil {
		return nil, "", err
	}
	defer db.Close()

	rows, err := db.Query(`SELECT id, metadata FROM user_login`)
	if err != nil {
		return nil, "", fmt.Errorf("query user_login: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, meta string
		if err := rows.Scan(&id, &meta); err != nil {
			return nil, "", err
		}
		var m loginMetadata
		if err := json.Unmarshal([]byte(meta), &m); err != nil {
			continue
		}
		if !strings.EqualFold(m.Platform, "facebook") || m.Cookies.Get(cookies.FBCookieXS) == "" {
			continue
		}
		ck := &cookies.Cookies{Platform: types.Facebook}
		ck.UpdateValues(m.Cookies.GetAll())
		ck.SetUserAgent(m.Cookies.GetUserAgent())
		return ck, id, nil
	}
	return nil, "", fmt.Errorf("no facebook login with cookies found in %s", dbPath)
}
