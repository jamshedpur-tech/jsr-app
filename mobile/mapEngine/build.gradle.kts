plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.kmp)
    alias(libs.plugins.compose.multiplatform)
    alias(libs.plugins.compose.compiler)
}

kotlin {
    android {
        namespace = "tech.jamshedpur.map"
        compileSdk {
            version = release(37) { minorApiLevel = 1 }
        }
        minSdk = 24
    }
    jvm()
    iosArm64()
    iosSimulatorArm64()

    sourceSets {
        commonMain.dependencies {
            // Compose, Coil and coroutine types appear in the public API (Modifier, Offset,
            // PlatformContext, ImageLoader, CoroutineScope), so consumers get them transitively.
            api(libs.compose.runtime)
            api(libs.compose.foundation)
            api(libs.compose.ui)
            api(libs.coil.compose)
            api(libs.coroutines.core)
            // Registers Coil's Ktor network fetcher for https:// tile URLs on every platform.
            implementation(libs.coil.network.ktor3)
        }
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation(libs.coroutines.test)
        }
    }
}
