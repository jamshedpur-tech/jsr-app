import SwiftUI
import UIKit

@main
struct JsrApp: App {
    @UIApplicationDelegateAdaptor(AppDelegate.self) private var delegate

    var body: some Scene {
        WindowGroup {
            ContentView()
        }
    }
}

final class AppDelegate: NSObject, UIApplicationDelegate {
    private let push = APNsBridge()

    func application(
        _ application: UIApplication,
        didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data
    ) {
        push.didRegister(deviceToken)
    }

    func application(
        _ application: UIApplication,
        didFailToRegisterForRemoteNotificationsWithError error: Error
    ) {
        push.registrationFailed(error)
    }
}

struct APNsBridge {
    func didRegister(_ token: Data) {
        // Phase 2: associate the latest opaque token with the signed-in device.
    }

    func registrationFailed(_ error: Error) {
        // Phase 2: report registration state to KMP and retry on next activation.
    }
}

struct KeychainTokenStore {
    enum StoreError: Error { case unavailable }

    // Fail explicitly until SecItem integration is available.
    func readRefreshToken() throws -> Data? { throw StoreError.unavailable }
    func saveRefreshToken(_ token: Data) throws { throw StoreError.unavailable }
    func deleteRefreshToken() throws { throw StoreError.unavailable }
}
