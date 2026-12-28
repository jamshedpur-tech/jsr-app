package tech.jamshedpur.benchmark

import androidx.benchmark.macro.CompilationMode
import androidx.benchmark.macro.FrameTimingMetric
import androidx.benchmark.macro.junit4.MacrobenchmarkRule
import androidx.test.uiautomator.By
import androidx.test.uiautomator.Direction
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Rule
import org.junit.Test

class ChatScrollBenchmark {
    @get:Rule val benchmark = MacrobenchmarkRule()

    // Fixture: signed in, #general selected, positioned at the newest message.
    // Preload 1,000 mixed messages, ending with "Benchmark message 1000".
    // Scope gestures to the reverse-layout LazyColumn containing that marker.
    // API 31+ target: < 1% of frameOverrunMs samples above zero.
    @Test
    fun flingThousandMessages() {
        lateinit var timeline: UiObject2
        benchmark.measureRepeated(
            packageName = "tech.jamshedpur.app",
            metrics = listOf(FrameTimingMetric()),
            compilationMode = CompilationMode.Partial(),
            iterations = 5,
            setupBlock = {
                pressHome()
                startActivityAndWait()
                check(device.wait(Until.hasObject(By.text("#general")), 10_000)) {
                    "Open #general before running the benchmark"
                }
                device.findObject(By.text("Jump to latest"))?.click()
                val list = By.scrollable(true).hasDescendant(By.text("Benchmark message 1000"))
                timeline = checkNotNull(device.wait(Until.findObject(list), 10_000)) {
                    "Expected the seeded 1,000-message chat timeline"
                }
                timeline.setGestureMargin(device.displayWidth / 10)
                device.waitForIdle()
            },
        ) {
            // Scroll up into history, then return to the newest messages.
            check(timeline.fling(Direction.UP)) { "No older messages to scroll through" }
            device.waitForIdle()
            timeline.fling(Direction.DOWN)
            device.waitForIdle()
        }
    }
}
