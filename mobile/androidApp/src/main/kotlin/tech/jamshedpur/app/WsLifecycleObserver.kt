package tech.jamshedpur.app

import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import tech.jamshedpur.shared.state.JsrAppContainer

class WsLifecycleObserver(private val container: JsrAppContainer) : DefaultLifecycleObserver {
    override fun onStart(owner: LifecycleOwner) = container.onAppForegrounded()
    override fun onStop(owner: LifecycleOwner) = container.onAppBackgrounded()
}
