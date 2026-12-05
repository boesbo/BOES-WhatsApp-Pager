package main

import (
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var (
	me     = jid("100@s.whatsapp.net")
	myLID  = jid("900@lid")
	friend = jid("222@s.whatsapp.net")
	room   = jid("123-456@g.us")
)

type rig struct {
	*service
	t *testing.T
}

func openRig(t *testing.T, path string) rig {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	s := &service{accountEvents: accountEvents{ctx: context.Background(), client: &whatsmeow.Client{Store: &store.Device{ID: &me, LID: myLID}}},
		db: db, output: io.Discard, view: snapshot{Status: "online", GroupsState: "ready"}}
	if err = inLedger(db, func(l *ledger) error { return l.account(me.String(), 100, false) }); err != nil {
		t.Fatal(err)
	}
	return rig{s, t}
}

func fixture(t *testing.T) rig { return openRig(t, filepath.Join(t.TempDir(), "state.sqlite")) }

func (r rig) pending(want int) {
	r.t.Helper()
	r.mu.Lock()
	r.publishLocked()
	r.mu.Unlock()
	if r.view.Status == "storageError" || r.view.Pending != want {
		r.t.Fatalf("pending=%d status=%s, want %d", r.view.Pending, r.view.Status, want)
	}
}

func (r rig) rule(key string, on bool, at int64) {
	r.t.Helper()
	if err := inLedger(r.db, func(l *ledger) error { return l.setRule(key, on, at) }); err != nil {
		r.t.Fatal(err)
	}
}

func msg(chat types.JID, id string, stamp int64, info *waE2E.ContextInfo) *events.Message {
	payload := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("test"), ContextInfo: info}}
	return &events.Message{Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: friend, IsGroup: chat.Server == types.GroupServer},
		ID: id, Timestamp: time.Unix(stamp, 0)}, Message: payload, RawMessage: payload}
}

func mention(id types.JID) *waE2E.ContextInfo {
	return &waE2E.ContextInfo{MentionedJID: []string{id.String()}}
}
func reply(id, author string) *waE2E.ContextInfo {
	return &waE2E.ContextInfo{StanzaID: proto.String(id), Participant: proto.String(author)}
}
func receipt(chat, who types.JID, kind types.ReceiptType, ids ...string) *events.Receipt {
	return &events.Receipt{MessageSource: types.MessageSource{Chat: chat, Sender: who, IsFromMe: who == me}, Type: kind, MessageIDs: ids}
}

func TestFourFiltersAndDeduplication(t *testing.T) {
	r := fixture(t)
	r.event(msg(friend, "direct", 101, nil))
	r.event(msg(room, "ordinary", 101, nil))
	r.event(msg(room, "tag-other", 101, mention(friend)))
	r.event(msg(room, "reply-other", 101, reply("theirs", friend.String())))
	r.pending(1)
	r.event(msg(room, "tag", 102, mention(myLID)))
	r.event(msg(room, "reply", 103, reply("old", me.String())))
	r.pending(3)
	r.change(func(l *ledger) error { return l.replaceGroups([]group{{ID: room.String(), Name: "Group"}}) })
	r.rule("group:"+room.String(), true, 104)
	r.pending(3)
	r.event(msg(room, "all", 105, nil))
	both := msg(room, "both", 105, mention(me))
	r.event(both)
	r.event(both)
	r.pending(5)
	r.rule("group:"+room.String(), false, 106)
	r.pending(4) // the double match still has its mention reason
	r.rule("mentions", false, 107)
	r.pending(2)
	r.rule("direct", false, 108)
	r.event(msg(friend, "off", 109, nil))
	r.pending(1)
}

func TestBaselinesSameSecondAndReplay(t *testing.T) {
	r := fixture(t)
	pre := msg(room, "prelink", 99, mention(me))
	r.event(pre)
	r.pending(0)
	r.rule("mentions", false, 104)
	old := msg(room, "before-toggle", 110, mention(me))
	r.event(old)
	r.rule("mentions", true, 110)
	r.event(old)
	r.event(msg(room, "arrived-after", 110, mention(me)))
	r.pending(1)
	r.event(&events.OfflineSyncPreview{})
	r.event(msg(room, "historic-same-second", 110, mention(me)))
	r.event(msg(room, "new-offline", 111, mention(me)))
	r.event(&events.OfflineSyncCompleted{})
	r.pending(2)
	r.rule("mentions", false, 112)
	r.rule("mentions", true, 113)
	r.event(msg(room, "new-offline", 111, mention(me)))
	r.pending(0)
}

func TestClearAlertsPersistsAndAllowsNewMatches(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.sqlite")
	r := openRig(t, file)
	direct := msg(friend, "direct", 120, nil)
	tagged := msg(room, "mention", 121, mention(me))
	r.event(direct)
	r.event(tagged)
	r.pending(2)

	r.change((*ledger).clearAlerts)
	r.pending(0)
	r.change((*ledger).clearAlerts)
	r.pending(0)
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}

	fresh := openRig(t, file)
	fresh.event(direct)
	fresh.event(tagged)
	fresh.pending(0)
	// An unseen message can arrive later with an earlier timestamp.
	fresh.event(msg(friend, "delayed", 119, nil))
	fresh.pending(1)
	fresh.event(msg(room, "new-mention", 122, mention(me)))
	fresh.pending(2)
}

func TestReadFromPhoneDuringSleep(t *testing.T) {
	r := fixture(t)
	r.event(msg(room, "A", 120, mention(me)))
	r.event(receipt(room, friend, types.ReceiptTypeRead, "A"))
	r.pending(1)
	r.event(&events.OfflineSyncPreview{})
	r.event(msg(room, "B", 121, mention(me)))
	r.event(&events.MarkChatAsRead{JID: room, Timestamp: time.Unix(140, 0), Action: &waSyncAction.MarkChatAsReadAction{
		Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(120),
			Messages: []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("A")}, Timestamp: proto.Int64(120)}}}}})
	r.event(msg(room, "A", 120, mention(me)))
	r.event(&events.OfflineSyncCompleted{})
	r.pending(1)
	r.event(receipt(room, myLID, types.ReceiptTypeReadSelf, "B"))
	r.pending(0)
}

func TestReceiptBeforeMessageAndTiedTimestamp(t *testing.T) {
	r := fixture(t)
	r.event(receipt(room, me, types.ReceiptTypeRead, "A"))
	r.event(msg(room, "A", 130, mention(me)))
	r.pending(0)
	r.event(msg(room, "C", 130, mention(me)))
	r.event(&events.MarkChatAsRead{JID: room, Timestamp: time.Unix(140, 0), Action: &waSyncAction.MarkChatAsReadAction{
		Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{
			LastMessageTimestamp: proto.Int64(130), Messages: []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("A")}}}}}})
	r.pending(1)
	r.event(&events.MarkChatAsRead{JID: room, Timestamp: time.Unix(160, 0), Action: &waSyncAction.MarkChatAsReadAction{
		Read: proto.Bool(true), MessageRange: &waSyncAction.SyncActionMessageRange{
			Messages: []*waSyncAction.SyncActionMessage{{Key: &waCommon.MessageKey{ID: proto.String("A")}}}}}})
	r.pending(1)
}

func TestDirectReadReceiptClearsEarlierMessages(t *testing.T) {
	r := fixture(t)
	r.event(msg(friend, "earlier", 120, nil))
	document := msg(friend, "document", 130, nil)
	document.Message = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{FileName: proto.String("test.xlsx")}}
	document.RawMessage = document.Message
	r.event(document)
	r.event(msg(friend, "same-second", 130, nil))
	r.event(msg(friend, "newer", 131, nil))
	r.event(msg(jid("333@s.whatsapp.net"), "another-chat", 121, nil))
	r.pending(5)

	r.event(receipt(friend, friend, types.ReceiptTypeRead, "document"))
	r.pending(5)
	r.event(receipt(friend, myLID, types.ReceiptTypePlayedSelf, "document"))
	r.pending(4)
	r.event(receipt(friend, myLID, types.ReceiptTypeReadSelf, "document"))
	r.pending(3)
	// An older message delivered after the receipt is also behind the read boundary.
	r.event(msg(friend, "late", 125, nil))
	r.pending(3)
}

func TestDirectReadReceiptWaitsForMessageTimestamp(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.sqlite")
	r := openRig(t, file)
	r.event(msg(friend, "earlier", 120, nil))
	r.event(receipt(friend, me, types.ReceiptTypeRead, "anchor"))
	r.pending(1)
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}

	fresh := openRig(t, file)
	fresh.event(msg(friend, "anchor", 130, nil))
	fresh.pending(0)
}

func TestDirectReadReceiptResolvesWhenAliasesMerge(t *testing.T) {
	r := fixture(t)
	alternate := jid("777@lid")
	r.event(msg(friend, "earlier", 120, nil))
	r.event(msg(friend, "anchor", 130, nil))
	r.event(receipt(alternate, me, types.ReceiptTypeReadSelf, "anchor"))
	r.pending(2)

	newer := msg(friend, "newer", 131, nil)
	newer.Info.SenderAlt = alternate
	r.event(newer)
	r.pending(1)
}

func TestGroupReadReceiptClearsEarlierAlerts(t *testing.T) {
	r := fixture(t)
	r.change(func(l *ledger) error { return l.replaceGroups([]group{{ID: room.String(), Name: "Group"}}) })
	r.rule("group:"+room.String(), true, 110)
	r.event(msg(room, "earlier", 120, nil))
	r.event(msg(room, "confirmed", 130, nil))
	r.event(msg(room, "same-second", 130, nil))
	r.event(msg(room, "newer", 131, nil))
	r.event(msg(friend, "other-chat", 121, nil))
	r.pending(5)

	r.event(receipt(room, friend, types.ReceiptTypeRead, "confirmed"))
	r.pending(5)
	r.event(receipt(room, myLID, types.ReceiptTypePlayedSelf, "confirmed"))
	r.pending(4)
	r.event(receipt(room, me, types.ReceiptTypeRead, "confirmed"))
	r.pending(3)
	r.event(msg(room, "late-replay", 125, nil))
	r.pending(3)
}

func TestGroupReadReceiptWaitsForMessageTimestamp(t *testing.T) {
	r := fixture(t)
	r.event(msg(room, "earlier-mention", 120, mention(me)))
	r.event(receipt(room, myLID, types.ReceiptTypeReadSelf, "anchor"))
	r.pending(1)
	r.event(msg(room, "anchor", 130, nil))
	r.pending(0)
}

func TestRepliesWithoutAuthorAndIgnoredPayloads(t *testing.T) {
	r := fixture(t)
	r.event(msg(room, "reply", 121, reply("my-old-id", "")))
	r.pending(0)
	out := msg(room, "my-old-id", 90, nil)
	out.Info.IsFromMe = true
	out.Info.Sender = me
	r.event(out)
	r.pending(1)
	otherChat := msg(jid("999@g.us"), "cross-chat", 122, reply("my-old-id", ""))
	r.event(otherChat)
	status := msg(types.StatusBroadcastJID, "status", 121, mention(me))
	r.event(status)
	edit := msg(room, "edited", 121, mention(me))
	edit.IsEdit = true
	r.event(edit)
	reaction := msg(friend, "reaction", 121, nil)
	reaction.Message = &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{}}
	r.event(reaction)
	quoted := msg(room, "quoted-mention", 121, &waE2E.ContextInfo{QuotedMessage: msg(room, "other", 110, mention(me)).Message})
	r.event(quoted)
	r.pending(1)
	r.event(receipt(room, me, types.ReceiptTypeRead, "reply"))
	waiting := msg(room, "waiting", 130, reply("late-original", ""))
	r.event(waiting)
	r.rule("replies", false, 131)
	r.rule("replies", true, 132)
	late := msg(room, "late-original", 115, nil)
	late.Info.IsFromMe = true
	r.event(late)
	r.pending(0)
}

func TestHistoryAndPersistence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state.sqlite")
	r := openRig(t, file)
	r.event(msg(room, "already-read", 120, mention(me)))
	r.event(msg(room, "later", 150, mention(me)))
	w := &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: proto.String("already-read"), Participant: proto.String(friend.String())}, MessageTimestamp: proto.Uint64(120), Message: msg(room, "", 120, mention(me)).Message}
	conv := &waHistorySync.Conversation{ID: proto.String(room.String()), UnreadCount: proto.Uint32(0), LastMsgTimestamp: proto.Uint64(120), Messages: []*waHistorySync.HistorySyncMsg{{Message: w}}}
	r.event(&events.HistorySync{Data: &waHistorySync.HistorySync{Conversations: []*waHistorySync.Conversation{conv}}})
	r.pending(1)
	r.db.Close()
	fresh := openRig(t, file)
	fresh.pending(1)
	fresh.event(receipt(room, myLID, types.ReceiptTypeReadSelf, "later"))
	fresh.pending(0)
	fresh.event(msg(room, "new", 170, mention(me)))
	fresh.pending(1)
	fresh.event(&events.LoggedOut{})
	fresh.pending(0)
}

func TestDirectChatPhoneAndLIDAliases(t *testing.T) {
	r := fixture(t)
	otherLID := jid("777@lid")
	r.event(receipt(otherLID, me, types.ReceiptTypeRead, "read-first"))
	m := msg(friend, "read-first", 140, nil)
	m.Info.SenderAlt = otherLID
	r.event(m)
	r.pending(0)
	m = msg(otherLID, "normal", 150, nil)
	m.Info.SenderAlt = friend
	r.event(m)
	r.pending(1)
	r.event(receipt(friend, me, types.ReceiptTypeRead, "normal"))
	r.pending(0)
	r.event(msg(friend, "lid-receipt", 151, nil))
	r.event(receipt(otherLID, me, types.ReceiptTypeReadSelf, "lid-receipt"))
	r.pending(0)
}
