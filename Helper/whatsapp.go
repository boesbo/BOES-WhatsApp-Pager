package main

import (
	"context"
	"sort"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type accountEvents struct {
	ctx    context.Context
	client *whatsmeow.Client
}

func userAddress(id types.JID) types.JID {
	id = id.ToNonAD()
	switch id.Server {
	case types.HostedServer, types.LegacyUserServer:
		id.Server = types.DefaultUserServer
	case types.HostedLIDServer:
		id.Server = types.HiddenUserServer
	}
	return id
}

func personal(id types.JID) bool {
	return id.User != "" && (id.Server == types.DefaultUserServer || id.Server == types.HiddenUserServer)
}

func (a accountEvents) own(id types.JID) bool {
	id = userAddress(id)
	return !id.IsEmpty() && (id == userAddress(a.client.Store.GetJID()) || id == userAddress(a.client.Store.GetLID()))
}

func jid(s string) types.JID { id, _ := types.ParseJID(s); return userAddress(id) }

func (a accountEvents) chat(l *ledger, id, alternative types.JID) (string, error) {
	id = userAddress(id)
	if id.User == "" {
		return "", nil
	}
	if id.Server == types.GroupServer {
		return id.String(), nil
	}
	if !personal(id) {
		return "", nil
	}
	alt := userAddress(alternative)
	if (!personal(alt) || alt.Server == id.Server) && a.client.Store.LIDs != nil {
		var err error
		alt, err = a.client.Store.GetAltJID(a.ctx, id)
		if err != nil {
			return "", err
		}
		alt = userAddress(alt)
	}
	if personal(alt) && alt.Server != id.Server {
		if id.Server == types.HiddenUserServer {
			id, alt = alt, id
		}
		return id.String(), l.mergeAlias(id.String(), alt.String())
	}
	if id.Server == types.HiddenUserServer {
		var chat string
		err := l.tx.QueryRow("SELECT COALESCE((SELECT phone FROM aliases WHERE lid=?),?)", id.String(), id.String()).Scan(&chat)
		return chat, err
	}
	return id.String(), nil
}

// Only inspect the outer, user-visible payload. A mention inside a quoted
// message or an edit/reaction must not be interpreted as a fresh notification.
func payload(m *waE2E.Message) (*waE2E.ContextInfo, bool) {
	if m == nil {
		return nil, false
	}
	var info *waE2E.ContextInfo
	hasContent := m.GetConversation() != ""
	m.ProtoReflect().Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch field.Name() {
		case "pollCreationMessageV4", "associatedChildMessage", "questionMessage", "questionReplyMessage", "eventCoverImage":
			if wrapper, ok := value.Message().Interface().(interface{ GetMessage() *waE2E.Message }); ok {
				info, hasContent = payload(wrapper.GetMessage())
			}
			return false
		case "extendedTextMessage", "imageMessage", "audioMessage", "videoMessage", "documentMessage", "stickerMessage",
			"instantImageMessage", "instantVideoMessage", "audioStickerMessage", "requestLocationMessage",
			"ptvMessage", "contactMessage", "contactsArrayMessage", "locationMessage", "liveLocationMessage",
			"pollCreationMessage", "pollCreationMessageV2", "pollCreationMessageV3", "pollCreationMessageV5", "pollCreationMessageV6",
			"eventMessage", "groupInviteMessage", "productMessage", "buttonsMessage", "buttonsResponseMessage", "listMessage",
			"listResponseMessage", "templateMessage", "templateButtonReplyMessage", "interactiveMessage", "interactiveResponseMessage",
			"albumMessage", "orderMessage", "stickerPackMessage", "musicMessage", "requestPhoneNumberMessage",
			"scheduledCallCreationMessage", "eventInviteMessage", "paymentInviteMessage", "sendPaymentMessage", "requestPaymentMessage":
			hasContent = true
			if msg, ok := value.Message().Interface().(interface{ GetContextInfo() *waE2E.ContextInfo }); ok {
				info = msg.GetContextInfo()
			}
			return false
		}
		return true
	})
	return info, hasContent
}

func (a accountEvents) message(l *ledger, e *events.Message, live bool) error {
	if e == nil || e.Info.ID == "" || e.Info.Timestamp.IsZero() {
		return nil
	}
	alt := e.Info.SenderAlt
	if e.Info.IsFromMe {
		alt = e.Info.RecipientAlt
	}
	chat, err := a.chat(l, e.Info.Chat, alt)
	if err != nil || chat == "" {
		return err
	}
	if pm := e.Message.GetProtocolMessage(); pm != nil && pm.GetType() == waE2E.ProtocolMessage_REVOKE {
		return l.readIDs(chat, []string{pm.GetKey().GetID()})
	}
	if e.IsEdit || e.Info.Edit != "" || e.RawMessage.GetProtocolMessage().GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
		return nil
	}
	info, visible := payload(e.Message)
	if !visible {
		return nil
	}
	n := note{chat: chat, id: e.Info.ID, stamp: e.Info.Timestamp.Unix(), mine: e.Info.IsFromMe, group: e.Info.Chat.Server == types.GroupServer}
	if !n.mine && (a.own(e.Info.Sender) || (!n.group && a.own(e.Info.Chat))) {
		return nil
	}
	for _, who := range info.GetMentionedJID() {
		if a.own(jid(who)) {
			n.mention = true
			break
		}
	}
	if original := info.GetStanzaID(); original != "" {
		sameChat := true
		if remote := info.GetRemoteJID(); remote != "" {
			remoteChat, err := a.chat(l, jid(remote), types.EmptyJID)
			if err != nil {
				return err
			}
			sameChat = remoteChat == chat
		}
		if sameChat {
			if author := info.GetParticipant(); author != "" {
				n.reply = a.own(jid(author))
			} else {
				n.quote = original
			}
		}
	}
	if err = l.record(n, live); err != nil {
		return err
	}
	if !n.mine && e.SourceWebMsg != nil && e.SourceWebMsg.GetStatus() >= waWeb.WebMessageInfo_READ && n.stamp >= l.start {
		return l.readIDs(chat, []string{n.id})
	}
	return nil
}

func (a accountEvents) receipt(l *ledger, e *events.Receipt) error {
	switch e.Type {
	case types.ReceiptTypeReadSelf, types.ReceiptTypePlayedSelf:
	case types.ReceiptTypeRead, types.ReceiptTypePlayed:
		// In grouped receipts Sender is filled per participant and IsFromMe
		// may be unset. A receipt from somebody else concerns our outgoing message.
		if !a.own(e.Sender) && !(e.IsFromMe && (e.Sender.IsEmpty() || a.own(e.SenderAlt))) {
			return nil
		}
	default:
		return nil
	}
	chat, err := a.chat(l, e.Chat, types.EmptyJID)
	if err != nil || chat == "" {
		return err
	}
	// Grouped receipts can inherit an alternate address from the enclosing event.
	// Advance a group only on an explicit self read or a confirmed own sender.
	if e.Type == types.ReceiptTypeReadSelf || (e.Type == types.ReceiptTypeRead &&
		(e.Chat.Server != types.GroupServer || a.own(e.Sender))) {
		return l.readThroughReceipt(chat, e.MessageIDs)
	}
	return l.readIDs(chat, e.MessageIDs)
}

func (a accountEvents) readRange(l *ledger, id types.JID, r *waSyncAction.SyncActionMessageRange, actionTime int64) error {
	chat, err := a.chat(l, id, types.EmptyJID)
	if err != nil || chat == "" {
		return err
	}
	last := r.GetLastMessageTimestamp()
	var ids []string
	for _, m := range r.GetMessages() {
		key := m.GetKey()
		if key.GetID() != "" {
			ids = append(ids, key.GetID())
			last = max(last, m.GetTimestamp())
		}
	}
	if last <= 0 && len(ids) == 0 {
		last = actionTime
	}
	if err = l.readIDs(chat, ids); err != nil {
		return err
	}
	// Prefer the actual message boundary to the later time the action was sent.
	// With no named last message, a reported last-message timestamp is inclusive.
	if len(ids) == 0 && r.GetLastMessageTimestamp() > 0 {
		last++
	}
	return l.readBefore(chat, last)
}

func (a accountEvents) history(l *ledger, h *waHistorySync.HistorySync) error {
	for _, conv := range h.GetConversations() {
		id := jid(conv.GetID())
		alt := jid(conv.GetLidJID())
		if id.Server == types.HiddenUserServer {
			alt = jid(conv.GetPnJID())
		}
		chat, err := a.chat(l, id, alt)
		if err != nil {
			return err
		}
		if chat == "" {
			continue
		}
		var stamps []int64
		var read []string
		newest := int64(conv.GetLastMsgTimestamp())
		for _, entry := range conv.GetMessages() {
			w := entry.GetMessage()
			if w == nil || w.GetKey().GetID() == "" || w.GetIgnore() {
				continue
			}
			m, err := a.client.ParseWebMessage(id, w)
			if err != nil {
				continue
			}
			if m.Info.IsFromMe {
				m.Info.RecipientAlt = alt
			} else {
				m.Info.SenderAlt = alt
			}
			if err = a.message(l, m, false); err != nil {
				return err
			}
			ts := m.Info.Timestamp.Unix()
			newest = max(newest, ts)
			if m.Info.IsFromMe {
				continue
			}
			if _, ok := payload(m.Message); !ok {
				continue
			}
			stamps = append(stamps, ts)
			if conv.UnreadCount != nil && conv.GetUnreadCount() == 0 && ts >= l.start {
				read = append(read, m.Info.ID)
			}
		}
		if conv.UnreadCount == nil {
			continue
		}
		if err = l.readIDs(chat, read); err != nil {
			return err
		}
		unread := int(conv.GetUnreadCount())
		switch {
		case unread == 0:
			// Snapshot IDs handle equality. A later live message in the same second survives.
			if err = l.readBefore(chat, newest); err != nil {
				return err
			}
		case unread <= len(stamps):
			sort.Slice(stamps, func(i, j int) bool { return stamps[i] > stamps[j] })
			if err = l.readBefore(chat, stamps[unread-1]); err != nil {
				return err
			}
		}
	}
	return nil
}
