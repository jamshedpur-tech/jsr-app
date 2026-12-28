import SwiftUI
import UIKit
#if canImport(ComposeApp)
import ComposeApp
#endif

struct ContentView: View {
    var body: some View {
        #if canImport(ComposeApp)
        ComposeHost().ignoresSafeArea(.keyboard)
        #else
        Text("Link ComposeApp to launch jamshedpur.tech")
            .padding()
        #endif
    }
}

#if canImport(ComposeApp)
private struct ComposeHost: UIViewControllerRepresentable {
    func makeUIViewController(context: Context) -> UIViewController {
        MainViewControllerKt.MainViewController()
    }

    func updateUIViewController(_ controller: UIViewController, context: Context) {}
}
#endif
