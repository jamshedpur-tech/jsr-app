plugins {
    alias(libs.plugins.android.feature)
}

android {
    namespace = "tech.jamshedpur.app.voice"
    compileSdk = 35
    defaultConfig {
        minSdk = 23
    }
}

dependencies {
    implementation(project(":androidApp"))
}
