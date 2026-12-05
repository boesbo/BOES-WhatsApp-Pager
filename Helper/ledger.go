package main

import (
	"database/sql"
	"errors"
	"strings"
)

const (
	directBit = 1 << iota
	mentionBit
	replyBit
	groupBit
)

var categories = map[string]int{"direct": directBit, "mentions": mentionBit, "replies": replyBit}

const schema = `
CREATE TABLE IF NOT EXISTS session (slot INTEGER PRIMARY KEY CHECK(slot=1), account TEXT NOT NULL, since INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS rules (key TEXT PRIMARY KEY, since INTEGER NOT NULL);
INSERT OR IGNORE INTO rules VALUES ('direct',1),('mentions',1),('replies',1);
CREATE TABLE IF NOT EXISTS groups (id TEXT PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS items (
	chat TEXT NOT NULL, id TEXT NOT NULL, stamp INTEGER NOT NULL DEFAULT 0,
	mine INTEGER NOT NULL DEFAULT 0, was_read INTEGER NOT NULL DEFAULT 0,
	reasons INTEGER NOT NULL DEFAULT 0, quote TEXT NOT NULL DEFAULT '',
	PRIMARY KEY(chat,id)
);
CREATE INDEX IF NOT EXISTS pending_items ON items(chat,stamp) WHERE reasons != 0 AND was_read = 0;
CREATE INDEX IF NOT EXISTS unresolved_quotes ON items(chat,quote) WHERE quote != '';
CREATE TABLE IF NOT EXISTS cursors (chat TEXT PRIMARY KEY, before_stamp INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS aliases (lid TEXT PRIMARY KEY, phone TEXT NOT NULL);
-- Retain the original table name so pending receipts survive upgrades.
CREATE TABLE IF NOT EXISTS pending_direct_reads (chat TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(chat,id));
`

type group struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selected bool   `json:"selected"`
}

type ledger struct {
	tx     *sql.Tx
	rules  map[string]int64
	start  int64
	merged map[string]bool
}

func inLedger(db *sql.DB, work func(*ledger) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	l := &ledger{tx: tx, rules: map[string]int64{}, merged: map[string]bool{}}
	err = tx.QueryRow("SELECT COALESCE((SELECT since FROM session WHERE slot=1),0)").Scan(&l.start)
	if err != nil {
		return err
	}
	rows, err := tx.Query("SELECT key,since FROM rules WHERE since>0")
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		var since int64
		if err = rows.Scan(&key, &since); err != nil {
			rows.Close()
			return err
		}
		l.rules[key] = since
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if err = work(l); err != nil {
		return err
	}
	return tx.Commit()
}

// A new device link has its own baseline, even if the same phone is linked again.
func (l *ledger) account(account string, now int64, fresh bool) error {
	var previous string
	err := l.tx.QueryRow("SELECT COALESCE((SELECT account FROM session WHERE slot=1),'')").Scan(&previous)
	if err != nil || (!fresh && previous == account) {
		return err
	}
	_, err = l.tx.Exec(`DELETE FROM session; DELETE FROM items; DELETE FROM cursors; DELETE FROM aliases;
		DELETE FROM pending_direct_reads; DELETE FROM groups; DELETE FROM rules WHERE key LIKE 'group:%'`)
	if err != nil {
		return err
	}
	if account != "" {
		_, err = l.tx.Exec("INSERT INTO session VALUES(1,?,?)", account, now)
	}
	return err
}

func (l *ledger) setRule(key string, enabled bool, now int64) error {
	bit, ok := categories[key]
	groupID, isGroup := strings.CutPrefix(key, "group:")
	if isGroup {
		bit = groupBit
		var exists bool
		err := l.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM groups WHERE id=?)", groupID).Scan(&exists)
		if err != nil || !exists {
			return err
		}
	} else if !ok {
		return nil
	}
	if enabled == (l.rules[key] > 0) {
		return nil
	}
	var since int64
	if enabled {
		since = now
	}
	_, err := l.tx.Exec("INSERT INTO rules VALUES(?,?) ON CONFLICT(key) DO UPDATE SET since=excluded.since", key, since)
	if err != nil || enabled {
		return err
	}
	if isGroup {
		_, err = l.tx.Exec("UPDATE items SET reasons=reasons & ~? WHERE chat=? AND reasons & ? != 0", bit, groupID, bit)
	} else {
		_, err = l.tx.Exec(`UPDATE items SET reasons=reasons & ~?, quote=CASE WHEN ? THEN '' ELSE quote END
			WHERE reasons & ? != 0 OR (? AND quote!='')`, bit, bit == replyBit, bit, bit == replyBit)
	}
	return err
}

type note struct {
	chat, id                    string
	stamp                       int64
	mine, group, mention, reply bool
	// A quoted message with no author can be resolved when its original arrives.
	quote string
}

func (l *ledger) record(m note, live bool) error {
	if m.id == "" || m.chat == "" || m.stamp <= 0 || l.start == 0 {
		return nil
	}
	if m.mine {
		_, err := l.tx.Exec(`INSERT INTO items(chat,id,stamp,mine) VALUES(?,?,?,1)
			ON CONFLICT(chat,id) DO UPDATE SET stamp=excluded.stamp,mine=1,reasons=0,quote=''`, m.chat, m.id, m.stamp)
		if err != nil {
			return err
		}
		_, err = l.tx.Exec("UPDATE items SET reasons=reasons|?,quote='' WHERE chat=? AND quote=?", replyBit, m.chat, m.id)
		if err != nil {
			return err
		}
		return l.resolveReadReceipts(m.chat)
	}
	// Wire timestamps have second precision. Only a new live delivery can qualify
	// in the activation second. Previously observed IDs never get reclassified.
	after := func(since int64) bool { return since > 0 && (m.stamp > since || (live && m.stamp == since)) }
	if !after(l.start) {
		return nil
	}
	reasons := 0
	if !m.group && after(l.rules["direct"]) {
		reasons |= directBit
	}
	if m.group && m.mention && after(l.rules["mentions"]) {
		reasons |= mentionBit
	}
	if m.group && after(l.rules["group:"+m.chat]) {
		reasons |= groupBit
	}
	quote := ""
	if after(l.rules["replies"]) {
		if m.reply {
			reasons |= replyBit
		} else if m.quote != "" {
			var own bool
			err := l.tx.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE chat=? AND id=? AND mine=1)", m.chat, m.quote).Scan(&own)
			if err != nil {
				return err
			}
			if own {
				reasons |= replyBit
			} else {
				quote = m.quote
			}
		}
	}
	_, err := l.tx.Exec(`INSERT INTO items(chat,id,stamp,reasons,quote,was_read)
		VALUES(?,?,?,?,?, ? < COALESCE((SELECT before_stamp FROM cursors WHERE chat=?),0))
		ON CONFLICT(chat,id) DO UPDATE SET stamp=excluded.stamp,reasons=excluded.reasons,
		quote=excluded.quote,was_read=MAX(items.was_read,excluded.was_read) WHERE items.stamp=0`,
		m.chat, m.id, m.stamp, reasons, quote, m.stamp, m.chat)
	if err != nil {
		return err
	}
	return l.resolveReadReceipts(m.chat)
}

func (l *ledger) clearAlerts() error {
	_, err := l.tx.Exec(`UPDATE items SET was_read=1
		WHERE reasons!=0 AND was_read=0 AND mine=0`)
	return err
}

// Keep receipts that precede the corresponding replayed message.
func (l *ledger) readIDs(chat string, ids []string) error {
	for _, id := range ids {
		if id == "" {
			continue
		}
		_, err := l.tx.Exec(`INSERT INTO items(chat,id,was_read) VALUES(?,?,1)
			ON CONFLICT(chat,id) DO UPDATE SET was_read=1`, chat, id)
		if err != nil {
			return err
		}
	}
	return nil
}

func (l *ledger) readThroughReceipt(chat string, ids []string) error {
	if err := l.readIDs(chat, ids); err != nil {
		return err
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := l.tx.Exec("INSERT OR IGNORE INTO pending_direct_reads VALUES(?,?)", chat, id); err != nil {
			return err
		}
	}
	return l.resolveReadReceipts(chat)
}

// Use the latest confirmed incoming message as the exclusive read boundary in its chat.
// Receipts can precede their messages, so keep their IDs until the timestamps are available.
func (l *ledger) resolveReadReceipts(chat string) error {
	var before int64
	var resolved int
	err := l.tx.QueryRow(`SELECT COALESCE(MAX(CASE WHEN item.mine=0 THEN item.stamp END),0),COUNT(*)
		FROM pending_direct_reads AS pending JOIN items AS item USING(chat,id)
		WHERE pending.chat=? AND item.stamp>0`, chat).Scan(&before, &resolved)
	if err != nil || resolved == 0 {
		return err
	}
	_, err = l.tx.Exec(`DELETE FROM pending_direct_reads WHERE chat=? AND EXISTS(
		SELECT 1 FROM items AS item WHERE item.chat=pending_direct_reads.chat
		AND item.id=pending_direct_reads.id AND item.stamp>0)`, chat)
	if err != nil {
		return err
	}
	return l.readBefore(chat, before)
}

// The watermark is exclusive. Named IDs disambiguate messages in the same second.
func (l *ledger) readBefore(chat string, before int64) error {
	if before <= 0 {
		return nil
	}
	_, err := l.tx.Exec(`INSERT INTO cursors VALUES(?,?) ON CONFLICT(chat) DO UPDATE
		SET before_stamp=MAX(before_stamp,excluded.before_stamp)`, chat, before)
	if err != nil {
		return err
	}
	_, err = l.tx.Exec("UPDATE items SET was_read=1 WHERE chat=? AND stamp>0 AND stamp<? AND was_read=0", chat, before)
	return err
}

// WhatsApp may identify the same direct chat by phone number or by LID.
func (l *ledger) mergeAlias(chat, alias string) error {
	if alias == "" || chat == alias || l.merged[alias] {
		return nil
	}
	l.merged[alias] = true
	result, err := l.tx.Exec(`INSERT INTO aliases VALUES(?,?) ON CONFLICT(lid) DO UPDATE
		SET phone=excluded.phone WHERE phone!=excluded.phone`, alias, chat)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 0 {
		return err
	}
	_, err = l.tx.Exec(`INSERT INTO items SELECT ?,id,stamp,mine,was_read,reasons,quote FROM items WHERE chat=?
		ON CONFLICT(chat,id) DO UPDATE SET stamp=MAX(stamp,excluded.stamp),mine=MAX(mine,excluded.mine),
		was_read=MAX(was_read,excluded.was_read),reasons=reasons|excluded.reasons,
		quote=CASE WHEN quote='' THEN excluded.quote ELSE quote END`, chat, alias)
	if err != nil {
		return err
	}
	_, err = l.tx.Exec("DELETE FROM items WHERE chat=?", alias)
	if err != nil {
		return err
	}
	_, err = l.tx.Exec("INSERT OR IGNORE INTO pending_direct_reads SELECT ?,id FROM pending_direct_reads WHERE chat=?", chat, alias)
	if err != nil {
		return err
	}
	_, err = l.tx.Exec("DELETE FROM pending_direct_reads WHERE chat=?", alias)
	if err != nil {
		return err
	}
	var before int64
	err = l.tx.QueryRow("SELECT COALESCE(MAX(before_stamp),0) FROM cursors WHERE chat IN (?,?)", chat, alias).Scan(&before)
	if err != nil {
		return err
	}
	if before > 0 {
		if err = l.readBefore(chat, before); err != nil {
			return err
		}
		_, err = l.tx.Exec("DELETE FROM cursors WHERE chat=?", alias)
	}
	if err != nil {
		return err
	}
	_, err = l.tx.Exec(`UPDATE items AS item SET reasons=reasons|?,quote='' WHERE chat=? AND quote!=''
		AND EXISTS(SELECT 1 FROM items AS original WHERE original.chat=item.chat AND original.id=item.quote AND original.mine=1)`, replyBit, chat)
	if err != nil {
		return err
	}
	return l.resolveReadReceipts(chat)
}

func (l *ledger) loadView() (map[string]bool, []group, int, error) {
	filters := map[string]bool{}
	for key := range categories {
		filters[key] = l.rules[key] > 0
	}
	var pending int
	err := l.tx.QueryRow("SELECT count(*) FROM items WHERE reasons!=0 AND was_read=0 AND mine=0").Scan(&pending)
	if err != nil {
		return nil, nil, 0, err
	}
	rows, err := l.tx.Query("SELECT id,name FROM groups ORDER BY name COLLATE NOCASE,id")
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	groups := []group{}
	for rows.Next() {
		var g group
		if err = rows.Scan(&g.ID, &g.Name); err != nil {
			return nil, nil, 0, err
		}
		g.Selected = l.rules["group:"+g.ID] > 0
		groups = append(groups, g)
	}
	return filters, groups, pending, rows.Err()
}

func (l *ledger) replaceGroups(groups []group) error {
	// Dropping a departed group also disables its rule. A later rejoin starts fresh.
	active := map[string]bool{}
	for _, g := range groups {
		active["group:"+g.ID] = true
	}
	for key := range l.rules {
		if strings.HasPrefix(key, "group:") && !active[key] {
			if err := l.setRule(key, false, 0); err != nil {
				return err
			}
		}
	}
	if _, err := l.tx.Exec("DELETE FROM groups"); err != nil {
		return err
	}
	for _, g := range groups {
		if g.ID == "" {
			return errors.New("empty group identifier")
		}
		if _, err := l.tx.Exec("INSERT INTO groups VALUES(?,?)", g.ID, g.Name); err != nil {
			return err
		}
	}
	return nil
}
