# BOES WhatsApp Pager

<p>
  <img src="Artwork/Previews/Appearances.png" width="386" height="226" alt="Light and dark app icons above two menu bar states. The chat bubble is outlined when idle and sits in a bright amber capsule when you have messages to read.">
</p>

You’re halfway through a paragraph. The project group is busy, and you’re waiting for someone to answer one particular question. Opening WhatsApp every few minutes costs you your place. **BOES WhatsApp Pager** puts a small **!B** chat bubble in the Mac menu bar. A glance tells you whether someone needs you, and you can finish your thought before you reply.

Choose direct messages, personal mentions, replies to your own messages, or every message in a group you follow. Read the last matching message on any linked device and the bubble returns to its outline on your Mac as soon as the read event syncs.

## What's new in v0.1.6

Reading a direct chat on a linked device now clears earlier alerts in that chat when WhatsApp confirms the more recent message as read. Newer messages and unread messages in other chats keep their alerts. [v0.1.6 release notes](https://github.com/boesbo/BOES-WhatsApp-Pager/releases/tag/v0.1.6)

## Get started

1. Download the macOS ARM64 ZIP, unzip it and move **BOES WhatsApp Pager.app** to Applications. The packaged build runs on Apple silicon Macs with macOS 13 or later. [Download the latest release](https://github.com/boesbo/BOES-WhatsApp-Pager/releases/latest)
2. Open the app and click the **!B bubble** in the menu bar. In WhatsApp on your phone, open **Linked devices → Link a device** and scan the QR code on the Mac.
3. Click the **gear** to choose your filters and followed groups. Direct messages, personal mentions and replies start enabled. The followed-groups list starts empty.
4. An **outlined bubble** means the pager has no matching unread messages. The **amber capsule** appears while a message that matches your filters is unread. If the connection drops, the menu shows the last known state until it reconnects.

Your first link starts with a clean slate. Each newly enabled filter or group starts counting at the time you enable it. A message that matches several filters counts once. When a quoted reply omits its author, the pager can identify it if WhatsApp has synced the original outgoing message ID.

This release uses an ad hoc signature and has no Apple notarization. If macOS asks you to review the downloaded app, Apple explains the first-open options in its guide. [Apple’s guide to opening downloaded apps](https://support.apple.com/en-us/102445)

## During a work session

For a writing session, leave **Personal mentions in groups** and **Replies to my messages** on. A colleague can get your attention with an @mention while the rest of the discussion carries on. On release day, follow the launch group to catch every new update. You can switch that group off again when the release is over.

Turn on **Play alert sound** in Settings to hear the built-in macOS **Pop** when the first matching unread message lights the amber indicator. The setting starts off. The pager restores existing unread messages silently at launch and plays again when a new message lights the indicator.

The pager’s preferences live inside the menu. **Settings** includes group search, **English**, **Español** and **Italiano**, plus **Open at Login** and **Show in Dock**. The language changes immediately and is remembered. Click **ⓘ** for app information. The version number opens the release notes for your installed build, and **View on GitHub** opens the project. The application icon adapts to light and dark appearances, and macOS tints the idle menu bar outline for its background.

## Connection and local data

The pager connects as its own linked WhatsApp device through whatsmeow, an unofficial client library. WhatsApp can change the protocol or restrict accounts that use unofficial clients. You can remove this device in WhatsApp on your phone. [whatsmeow](https://github.com/tulir/whatsmeow) · [WhatsApp linked devices](https://faq.whatsapp.com/378279804439436/)

Session keys stay in your macOS user account. The indicator database stores message identifiers, timestamps, filter matches, read state and group names. Its records omit message bodies. The prototype and this release share the same local data directory, so an upgrade picks up your existing link and selections.

## Build and test

The app targets macOS 13 or later. Building requires Xcode 26 or later for Icon Composer and Go 1.26 or later for the bundled helper. The build script produces an app for the Mac’s current architecture and links the system SQLite library.

~~~sh
./Scripts/build-app.sh "$HOME/Applications"
open "$HOME/Applications/BOES WhatsApp Pager.app"
(cd Helper && go test -race ./... && go vet ./...)
~~~

To prepare a local release from a Git commit, run the following command. The script writes the app ZIP and a source archive with the helper’s pinned Go dependencies to `dist/`.

~~~sh
./Scripts/package-release.sh
~~~

An ad hoc signature is the default. Set `BOES_CODE_SIGN_IDENTITY` to a signing identity in your Keychain if you use one.

The live pilot verified QR pairing, loading joined groups and a direct message turning the indicator on and back off on read. Automated tests cover mentions and quoted replies, overlapping filters, phone-number and LID aliases, activation boundaries, persistence and a read received while the Mac is asleep followed by a newer unread message.

## Components and artwork

The UI uses SwiftUI hosted in a native AppKit status menu. The application artwork is a layered Icon Composer document. The round part of the chat bubble and the original BOES **!B** mark are centered on the tile, with separate glass layers and light and dark treatments. The menu bar uses an 18-point template for the idle outline and a 22-by-20-point original-color vector for the amber capsule. [Apple Icon Composer](https://developer.apple.com/documentation/xcode/creating-your-app-icon-using-icon-composer)

The Go helper includes whatsmeow, libsignal (GPLv3) and go-sqlite3. Each release includes the helper’s corresponding source and pinned dependencies in the `-source.tar.gz` archive alongside the app. License notices ship inside the app at `Contents/Resources/Third-Party-Notices.txt`. [whatsmeow](https://github.com/tulir/whatsmeow) · [libsignal](https://github.com/tulir/libsignal-protocol-go) · [go-sqlite3](https://github.com/mattn/go-sqlite3)
