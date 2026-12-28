plugins {
    alias(libs.plugins.android.feature)
}

android {
    namespace = "tech.jamshedpur.app.voice"
    compileSdk {
        version = release(37) { minorApiLevel = 1 }
    }
    defaultConfig {
        minSdk = 23
    }
}

dependencies {
    implementation(project(":androidApp"))
}
