# SR Code for Android

A native Kotlin client for SR Code. It talks to SR Code's HTTP API directly and
does not use a WebView or a cross-platform UI runtime.

## Features

- Add, edit, remove, and switch between multiple SR Code servers.
- Keep a separate login cookie for each server, with password and 2FA sign-in.
- Search sessions by title, project, agent or model. Filter running, unread, pending review and archived sessions.
- Read and copy replies, expand tool output, load older turns and stop the active turn.
- Attach multiple photos to a message or new session. Preview, replace or remove any photo before sending.
- Answer agent questions and choose the permission options offered by each agent.
- Choose a workspace, agent, model, planner, reasoning level and approval mode when starting a session.
- Follow the system light or dark theme. Open the same session in a browser for the full web tools.

## Using the app

The inbox groups conversations by workspace. Tap the folder icon to jump
to a workspace in the current view, the magnifying glass to search sessions,
or the server name to switch servers or refresh the list. **Archived** and **New chat** stay at
the bottom of the inbox as you scroll.
The agent icon identifies the session provider. The second line shows its
status, a draft or a message preview. When you leave a draft, the list shows its first line or photo
count. Returning to that chat restores your draft while the app is open.
For a chat you have opened, the app can also show a recent message preview
until the next activity. It does not fetch every transcript to build the list.

By default, the most recently active workspace appears first. If two folders share a name, the
list includes enough of their parent paths to tell them apart. Tap a folder
to collapse or expand it, or tap **+** beside it to start a session there.
Searching or changing filters reveals matching sessions. Clear the search
and return to **All** to restore the groups you collapsed.

Tap the pin beside a workspace to keep it at the top. The last one you pin
appears first. Tap it again to return that workspace to its place by latest
activity, including new agent replies. The app stores pins on this device
for each server separately. Browser pins are saved in that browser.

On foldables such as the Mate X6, the panel button is available from 600 dp
of usable width. The list and chat open side by side when there is room for
at least 280 dp of list and 416 dp of conversation at standard text size.
Increasing the system text size reserves more space for the conversation.
In a narrower window, opening a chat gives it the full width. Tap the panel
button to switch layouts. Folding the phone keeps the chat, draft and photos
visible. Use Back to return to the session list. Resizing alone does not open
a conversation or mark it as read.

Swipe across the agent row in **New chat** and tap an agent to select it.
The model, planner and reasoning choices follow the selected agent.
On wide screens the new-session form places the task and attachments beside
the workspace, agent and model settings. On narrow screens, choose the settings above the message box and tap **Send message** to start the conversation.

**Running** shows active work. **Review** collects requests for a decision,
including questions. **Unread** shows completed replies. Reaching the latest
reply sends the server a receipt for that version of the conversation.

Within a workspace, sessions from all agents share a single list. The most recent
message or agent activity moves a session to the top. Tap **…** on a session
or long-press its row to open **Session options**. Swipe left on a row to
reveal **Archive** or **Restore**, then tap the action to confirm. **Archive session** hides
it from the main list. Open **Archived** and choose **Restore session** to
bring it back. Confirming **Delete session** stops any active turn and
permanently removes the conversation and its subagent transcripts.

Tap the automation and subagent counts under a parent conversation to expand
each group independently. Both start collapsed. Children follow their parent
even across worktrees. Manual `codex exec` sessions stay in their workspace.

Scheduled runs appear newest first. Runs without a visible parent remain
available under **Automations**. Search and **Review** show matching runs
directly. Scheduled runs do not change workspace order or add to **Running**
and **Unread**. All supported agents share the same
[automation marker](../README.md#group-scheduled-runs). The parent and run
must belong to the same agent. Kiro legacy transcripts remain read-only.

Tap the magnifier in a chat to browse recent prompts or search the loaded
prompts, replies and code. Tap a result to return to the matching message.
Tap **Search all** to find older prompts and replies without loading the full chat.
**Plan** shows the current checklist or labels the last recorded plan. Tap the
tab again to refresh it. **Files** groups recorded edits by path. **Failures**
collects failed commands and tool results. Open an item to copy it, quote it
or reuse a prompt in your draft. Long excerpts are marked. **Fork from this reply**
opens a separate session when an idle Claude Code, Codex or Pi conversation
has a supported fork point. This leaves the files on disk unchanged.

In a writable chat, select text in a reply or code block and choose **Quote**.
When the agent records a patch, **Review** below the reply lets you select lines
across files in that turn. **Add to draft** appends their paths and text
to your existing message. Old and new line numbers come from the patch.
Excerpts without coordinates use **added** or **removed**. Add your own
comments and tap Send when ready.

Replies support headings, nested lists, task lists, quotes, reference links,
emphasis, strikethrough and code blocks. Tables keep Markdown column
alignment and wrap long labels so short numbers stay together. Swipe sideways
inside a wide table or code block to see the remaining columns.
Code wraps to fit by default. Tap **Unwrap** to view the original lines
and scroll sideways. Tap **Wrap** to fit them to the screen again.
The chat remembers wrapping for each reply block while the agent streams
more text. The copy button on a code block copies just the source, including
indentation. The button beside the step count copies the full reply.

Tap the step count below a reply to see the tool list and activity summary.
Tap a tool to inspect its output or recorded changes. Scroll up to pause automatic scrolling.
Tap **↓ Latest** above the message field to jump to the end of the last reply.
The button reads **↓ New** when more text arrives while you read.

When the server identifies an active turn, the empty composer shows a stop
button. Type a follow-up or attach a photo to switch the button to Send.
**Stop current turn** remains available in the session menu.

With an updated server, the chat header shows the current activity, including
Codex MCP progress and Antigravity timer countdowns. After 90 seconds without
new activity or 90 seconds past a known timer, the header shows the quiet
period. The turn stays active. If a send loses its response, the app checks the
server's receipt. Check the chat before retrying an unconfirmed message.

- **Send** queues a follow-up. **Insert into current turn** sends the draft to the running agent when supported (Codex, DeepSeek, Kimi Code, OpenCode 2, Kiro and Pi).
- Tap the queue bar to see waiting messages. **Insert** uses the running model and leaves the draft alone. **Send next** moves a message to the front of the queue. Use **•••** to edit the text in place or remove a message. Editing preserves the attachments, selected model and position.
- In an Antigravity session, choose **Let Antigravity review tool calls** for native review starting with the next prompt.
- For OpenCode 2, **Model variant** lists the model's available options, including **Persistent** where supported.
- **Export Markdown** in the session menu opens Android's document picker. The file includes recorded tool commands, edits and results. Review it before sharing.

A bar above the composer shows the first waiting message and queue size.
Tap it to read all waiting messages or remove one. Stopping a turn can
leave an idle session with a paused queue. Choose **Resume queue** to send
those messages in order. If delivery is unconfirmed, check the conversation
before choosing **Retry and resume** to avoid a duplicate. While paused,
the app keeps new text and photos in the draft. Removing a queued message
does not stop an active turn.

The photo button accepts PNG, JPEG, WebP and GIF images. Select several at
once or open the picker again to append more. Tap a thumbnail to preview or
replace it, or use its × to remove it. Files upload when you send. If sending
fails, the draft and selected images stay in the composer for retry.
Sent photos appear in the chat. Tap a thumbnail for a larger preview.

Use **Session options → Open session in browser** for the terminal and
other web features. The browser uses its own login. The app polls while
the conversation is open and does not provide background notifications.

### Reading and text size

The app follows the device font size. On a narrow display, swipe across the
filter row to reach more filters. On an unfolded phone, the conversation and
session list share the window. The space available above the keyboard limits
the height of a multiline draft. Scroll inside the field to see a longer draft.

The Android client parses Markdown locally with commonmark-java **0.33.0**
and its GFM tables, GFM strikethrough and task list extensions. Android views
draw the result. HTML is inert, remote images in Markdown are represented
by their labels, and only HTTP or HTTPS links open in a browser. Uploaded
photos use the authenticated attachment API. See the
[commonmark-java license](licenses/commonmark-java.txt), also packaged in
the APK as `META-INF/LICENSE.txt`.

## Screenshots

The screens below use sample conversations on an Android emulator.

### Switch servers

![Android server switcher](../docs/images/android-servers.png)

### Browse sessions by workspace

![Android session list](../docs/images/android-sessions.png)

### Unfolded display

![Session list and conversation on an unfolded display](../docs/images/android-unfolded.png)

### Chat and questions

![Android chat and tool output](../docs/images/android-chat.png)

![Android question sheet](../docs/images/android-question.png)

### Create a session

![Android new session form](../docs/images/android-new-session.png)

## Build

Build with the following tools and device.

- JDK 17 or newer
- Android SDK Platform 35
- Android SDK Build-Tools 35
- Android 8.0 (API 26) or newer on the target device

From the `android` directory, run the tests, build the APK and run lint.

```sh
./gradlew testDebugUnitTest assembleDebug lintDebug
```

Install the debug APK on a connected device with USB debugging enabled.

```sh
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

### Check scrolling on a device

1. Open a chat with a reply that contains several screens of code followed by
   a final paragraph. The last paragraph should be visible when the chat opens.
2. Scroll up, tap **Unwrap** on a code block and wait for the agent to append
   text. Check that the same lines remain visible and **↓ New** appears.
3. Tap **↓ New** once. Check that the final paragraph is visible above the
   composer and the jump button disappears.
4. Resize the chat or unfold the device. Scroll up and tap **↓ Latest**.
   The last line should still be visible, including with the keyboard open.

### Signed release APK

To sign local release builds, set `srCode.releaseSigningDir` in the untracked
`android/local.properties` to an absolute directory outside the repository.
It must contain a PKCS12 keystore named `release.p12` with alias `srcode`
and a `release.pass` file containing the password shared by the store and key.
Restrict access to both files and keep the same key for updates.

From `android/`, with Android SDK Build-Tools on your path, run

```sh
./gradlew :app:assembleRelease
apksigner verify --verbose --print-certs --min-sdk-version 23 app/build/outputs/apk/release/app-release.apk
```

The verification starts at API 23 to check the V1 signature alongside V2
and V3. The app still requires API 26 or later. Without a signing directory,
Gradle produces `app-release-unsigned.apk`, which cannot be installed directly.

### Optional default address

To prefill the first connection screen for a personal build, add
`srCode.defaultServer=https://srcode.example.com` to the untracked
`android/local.properties` file. The first connection requires tapping **Connect**.
Saved servers take precedence. Anyone with the APK can read this address.
For a build without a personal endpoint, pass `-PsrCode.defaultServer=` to Gradle.
Never put a password, token or cookie in the URL.

## Connect a server

1. Start SR Code on the host and set a password as described in the
   [remote access guide](../docs/remote-access.md).
2. Make the host reachable from the phone through HTTPS, LAN, or Tailscale.
3. Enter the server URL on first launch, then tap **Connect**. For another server,
   tap the server name in the header and choose **Add server**.
4. Verify the destination and sign in with your password or authenticator code.
   The cookie is stored in the app's private storage for that server.

`127.0.0.1` and `localhost` refer to the phone itself, not the computer running
SR Code. Use the host's LAN, VPN, or public address instead. HTTP is supported
for trusted local networks; HTTPS is recommended for remote access.

## Project layout

- `MainActivity.kt` — server management and session list
- `Inbox.kt` and `SessionActions.kt` — conversation previews, gestures and actions
- `Images.kt` and `ChatPhotos.kt` — image selection, uploads and transcript thumbnails
- `SessionGroups.kt` — workspace labels, filtering and grouping
- `Workspace.kt` — adaptive session list and conversation layout
- `ChatPane.kt` — transcript, messages and read receipts
- `TranscriptBlocks.kt` and `TranscriptText.kt` — parsing and native reply rendering
- `Interactions.kt` — question forms and permission responses
- `NewSessionActivity.kt` — new-session picker and prompt
- `ApiClient.kt` — SR Code HTTP API and JSON mapping
- `ServerStore.kt` — per-server settings and cookies
- `FormattingTest.kt`, `MobileTest.kt`, `SessionGroupsTest.kt`, `TranscriptBlocksTest.kt` and `WorkspaceTest.kt` — local JVM unit tests

The app uses package ID `com.srstack.srcode`, requires SDK 26 and targets SDK 35.
