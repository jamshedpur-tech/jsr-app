package tech.jamshedpur.baselineprofile

import androidx.benchmark.macro.junit4.BaselineProfileRule
import androidx.test.uiautomator.By
import androidx.test.uiautomator.Direction
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.Until
import org.junit.Rule
import org.junit.Test

class BaselineProfileGenerator {
    @get:Rule val profile = BaselineProfileRule()

    @Test
    fun coldStart() = profile.collect(
        packageName = "tech.jamshedpur.app",
        includeInStartupProfile = true,
    ) {
        pressHome()
        startActivityAndWait()
    }

    // Keep chat code out of the startup dex layout. Use a signed-in fixture
    // with #welcome and #general available in the Jamshedpur Tech community.
    @Test
    fun enterAndSwitchChannels() = profile.collect(
        packageName = "tech.jamshedpur.app",
    ) {
        pressHome()
        startActivityAndWait()
        // The intro can finish automatically before UI Automator sees it.
        device.wait(Until.findObject(By.textContains("Tap to enter")), 1_000)?.click()
        device.openChannel("welcome")
        device.openChannel("general")
        val list = By.scrollable(true).hasDescendant(By.text("Benchmark message 1000"))
        val chat = checkNotNull(device.wait(Until.findObject(list), 10_000)) {
            "Seed #general with 1,000 messages before collecting the profile"
        }
        chat.setGestureMargin(device.displayWidth / 10)
        chat.fling(Direction.UP)
        device.waitForIdle()
        chat.fling(Direction.DOWN)
        device.waitForIdle()
    }

    private fun UiDevice.openChannel(name: String) {
        checkNotNull(wait(Until.findObject(By.desc("Open channels")), 5_000)) {
            "Expected the channel drawer button"
        }.click()
        checkNotNull(wait(Until.findObject(By.text(Regex("#?$name").toPattern())), 5_000)) {
            "Missing #$name in the channel drawer"
        }.click()
        check(wait(Until.hasObject(By.text("#$name")), 5_000)) {
            "Channel switch to #$name did not complete"
        }
    }
}
