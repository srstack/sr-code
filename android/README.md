# SR Code for Android

A native Kotlin client for SR Code. It talks to SR Code's HTTP API directly and
does not use a WebView or a cross-platform UI runtime.

## Features

- Add, edit, remove, and switch between multiple SR Code servers.
- Keep a separate login cookie for each server, with password and 2FA sign-in.
- Search sessions by title, project, agent or model. Filter running, unread and pending review sessions.
- Read and copy replies, expand tool output, load older turns and stop the active turn.
- Attach a photo using the system picker and open uploaded images in the chat.
- Answer agent questions and choose the permission options offered by each agent.
- Choose a workspace, agent, model, planner, reasoning level and approval mode when starting a session.
- Follow the system light or dark theme. Open the same session in a browser for the full web tools.

## Using the app

Sessions are grouped by workspace on both narrow and wide screens. By default,
the most recently active workspace appears first. If two folders share a name, the
list includes enough of their parent paths to tell them apart. Tap a folder
to collapse or expand it, or tap **+** beside it to start a session there.
Searching or changing filters reveals matching sessions. Clear the search
and return to **All** to restore the groups you collapsed.

Tap the pin beside a workspace to keep it at the top. The last one you pin
appears first. Tap it again to return that workspace to its place by latest
activity, including new agent replies. The app stores pins on this device
for each server separately. Browser pins are saved in that browser.

On foldables such as the Mate X6, SR Code uses two panes when the window
has at least 600 dp of usable width. Select a session on the left to open
its conversation on the right. Folding the phone or narrowing the window
keeps the current chat, draft and attached image visible. Use Back to
return to the session list. Changing the window size alone does not open
a conversation or mark it as read.

On wide screens the new-session form places the task and attachment beside
the workspace, agent and model settings. The form stacks on narrow screens.

**Running** shows active work. **Review** collects requests for a decision,
including questions. **Unread** shows completed replies. Reaching the latest
reply sends the server a receipt for that version of the conversation.

Tap a tool row to expand its command output or recorded changes. Tap the
photo button to attach one PNG, JPEG, WebP or GIF. An image is uploaded
only when you submit the task or message.

Use **Session options → Open session in browser** for the terminal and
other web features. The browser uses its own login. The app polls while
the conversation is open and does not provide background notifications.

## Screenshots

The screens below use a local demo server with sample data.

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
- `SessionGroups.kt` — workspace labels, filtering and grouping
- `Workspace.kt` — adaptive session list and conversation layout
- `ChatPane.kt` — transcript, messages and read receipts
- `Interactions.kt` — question forms and permission responses
- `NewSessionActivity.kt` — new-session picker and prompt
- `ApiClient.kt` — SR Code HTTP API and JSON mapping
- `ServerStore.kt` — per-server settings and cookies
- `FormattingTest.kt`, `MobileTest.kt`, `SessionGroupsTest.kt` and `WorkspaceTest.kt` — local JVM unit tests

The app uses package ID `com.srstack.srcode`, requires SDK 26 and targets SDK 35.
