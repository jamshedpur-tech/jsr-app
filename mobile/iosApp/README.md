# Phase 2 iOS host

Add both Swift files to a SwiftUI application target in Xcode. Use JsrApp as
the sole entry point. This scaffold has no Xcode project or signing settings.
Until the framework is linked, ContentView shows a setup message.

## Shared UI

Export the composeApp iOS targets as a framework named `ComposeApp`. In its
iosMain source set, expose the following top-level factory in
`MainViewController.kt` once the shared root composable is available.

```kotlin
import androidx.compose.ui.window.ComposeUIViewController

fun MainViewController() = ComposeUIViewController { App() }
```

Link the matching iosArm64 or iosSimulatorArm64 framework in Xcode.
ComposeHost creates the controller once per SwiftUI view identity.
Verify launch, keyboard insets and foreground resume on both targets.

## Native integration still required

- Enable Push Notifications and request authorization in context before
  calling `registerForRemoteNotifications()`. Forward APNs registration
  changes through APNsBridge to the signed-in session and unlink on logout.
  Both delegate callbacks currently discard their inputs.
- Implement KeychainTokenStore with Security.framework generic password items
  scoped by service and account. Use device-only accessibility, handle missing
  items separately from read errors, and delete on logout. The stub throws
  on every operation. Keep tokens out of logs and UserDefaults.
