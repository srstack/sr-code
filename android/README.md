# SR Code for Android

A native Kotlin client for SR Code. It talks to SR Code's HTTP API directly and
does not use a WebView or a cross-platform UI runtime.

## Features

- Add, edit, remove, and switch between multiple SR Code servers.
- Keep a separate login cookie for each server, with password and 2FA sign-in.
- Browse sessions, read transcripts, and send messages.
- Respond to permission requests with Allow, Deny, or Allow always.
- Create sessions with workspace, agent, model, and reasoning-effort pickers.
- Poll active conversations for new messages and permission requests.

## Screenshots

The screens below use a local demo server with sample data.

### Switch servers

![Android server switcher](../docs/images/android-servers.png)

### Browse sessions

![Android session list](../docs/images/android-sessions.png)

### Chat and permissions

![Android chat and permission actions](../docs/images/android-chat.png)

### Create a session

![Android new session form](../docs/images/android-new-session.png)

## Build

Requirements:

- JDK 17 or newer
- Android SDK Platform 35
- Android SDK Build-Tools 35
- Android 8.0 (API 26) or newer on the target device

From this directory:

```sh
./gradlew testDebugUnitTest assembleDebug lintDebug
```

The installable debug APK is written to:

```text
app/build/outputs/apk/debug/app-debug.apk
```

Install it on a connected device with USB debugging enabled:

```sh
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

## Connect a server

1. Start SR Code on the host and set a password as described in the
   [remote access guide](../docs/remote-access.md).
2. Make the host reachable from the phone through HTTPS, LAN, or Tailscale.
3. Open **Servers → Add** in the app.
4. Enter a display name and the server URL, including the scheme and port, for
   example `https://srcode.example.com` or `http://100.x.y.z:7777`.
5. Sign in when prompted. The cookie is stored only in the app's private
   storage for that server.

`127.0.0.1` and `localhost` refer to the phone itself, not the computer running
SR Code. Use the host's LAN, VPN, or public address instead. HTTP is supported
for trusted local networks; HTTPS is recommended for remote access.

## Project layout

- `MainActivity.kt` — server management and session list
- `ChatActivity.kt` — transcript, messages, and permission responses
- `NewSessionActivity.kt` — new-session picker and prompt
- `ApiClient.kt` — SR Code HTTP API and JSON mapping
- `ServerStore.kt` — per-server settings and cookies
- `FormattingTest.kt` — local JVM unit tests

Minimum SDK: 26. Target and compile SDK: 35. Package:
`com.srstack.srcode`.
