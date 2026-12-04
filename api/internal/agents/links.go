package agents

import (
	"context"
	"crypto/rand"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"mcp-relay/api/internal/database"
	"mcp-relay/api/internal/security"
)

// Chat identity linking (AAP §7.7): the user gets a one-time code in the
// portal, sends it to the agent in chat, and the agent redeems it.

// LinkCodeTTL is how long a code can be redeemed.
const LinkCodeTTL = 10 * time.Minute

const (
	externalPrefix = "external:"
	linkCodeLength = 12
	// 32 symbols without look-alikes (no I, L, O, U): 60 bits per code.
	linkAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var (
	uuidPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	systemPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

var (
	// ErrBadCode means the code is unknown, used or expired.
	ErrBadCode = errors.New("link code is invalid, used or expired")
	// ErrLinkTaken means the chat identity belongs to another user.
	ErrLinkTaken = errors.New("chat identity is linked to another user")
)

// ParseExternal splits "external:<system>:<id>" (the prefix is optional). The
// system is lower-cased; the id is kept as given and may contain colons.
func ParseExternal(value string) (system, id string, ok bool) {
	system, id, found := strings.Cut(strings.TrimPrefix(strings.TrimSpace(value), externalPrefix), ":")
	system = strings.ToLower(system)
	if !found || !systemPattern.MatchString(system) || id == "" || len(id) > 256 ||
		strings.ContainsFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return "", "", false
	}
	return system, id, true
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, code))
}

// CreateLinkCode issues a single-use code for a user, replacing earlier ones.
func CreateLinkCode(ctx context.Context, db *database.DB, userID string) (string, time.Time, error) {
	raw := make([]byte, linkCodeLength)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	for i, b := range raw {
		raw[i] = linkAlphabet[int(b)%len(linkAlphabet)] // 256 is a multiple of 32: unbiased
	}
	code := string(raw)
	var expires time.Time
	err := db.Transaction(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`DELETE FROM link_codes WHERE user_id = $1 OR expires_at <= now()`, userID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO link_codes (code_hash, user_id, expires_at)
			VALUES ($1, $2, now() + make_interval(secs => $3)) RETURNING expires_at`,
			security.SHA256Hex(code), userID, LinkCodeTTL.Seconds()).Scan(&expires)
	})
	return code, expires, err
}

// Link is a chat identity of a user.
type Link struct {
	ID     string
	UserID string
}

// RedeemLinkCode consumes a code and stores the link for its user. The code is
// spent only when the link is stored.
func RedeemLinkCode(ctx context.Context, db *database.DB, code, system, externalID, agentID string) (*Link, error) {
	var link Link
	err := db.Transaction(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			UPDATE link_codes SET used_at = now()
			 WHERE code_hash = $1 AND used_at IS NULL AND expires_at > now()
			 RETURNING user_id::text`, security.SHA256Hex(normalizeCode(code))).Scan(&link.UserID)
		if database.IsNoRows(err) {
			return ErrBadCode
		}
		if err != nil {
			return err
		}
		// Never move an identity between accounts: its holder unlinks first.
		err = tx.QueryRow(ctx, `
			INSERT INTO user_links AS l (user_id, system, external_id, linked_by_agent_id)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (system, external_id, linked_by_agent_id) DO UPDATE SET created_at = l.created_at
			 WHERE l.user_id = excluded.user_id
			RETURNING id::text`, link.UserID, system, externalID, agentID).Scan(&link.ID)
		if database.IsNoRows(err) {
			return ErrLinkTaken
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &link, nil
}
