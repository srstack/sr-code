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

### Browse sessions

![Android session list](../docs/images/android-sessions.png)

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
- `ChatActivity.kt` — transcript, messages and read receipts
- `Interactions.kt` — question forms and permission responses
- `NewSessionActivity.kt` — new-session picker and prompt
- `ApiClient.kt` — SR Code HTTP API and JSON mapping
- `ServerStore.kt` — per-server settings and cookies
- `FormattingTest.kt` and `MobileTest.kt` — local JVM unit tests

The app uses package ID `com.srstack.srcode`, requires SDK 26 and targets SDK 35.
