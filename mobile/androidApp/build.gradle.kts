plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.compose.compiler)
    alias(libs.plugins.baselineprofile)
}

if (file("google-services.json").isFile) {
    apply(plugin = libs.plugins.google.services.get().pluginId)
}

// Radar basemap tiles, e.g. -PjsrTileBaseUrl=https://tiles.jamshedpur.tech/v1 for staging builds.
// Empty keeps the offline schematic backdrop and makes no tile requests.
val tileBaseUrl = providers.gradleProperty("jsrTileBaseUrl").getOrElse("").trim()
val apiBaseUrlOverride = providers.gradleProperty("jsrApiBaseUrl").getOrElse("").trim()
val wsBaseUrlOverride = providers.gradleProperty("jsrWsBaseUrl").getOrElse("").trim()
val mediaBaseUrlOverride = providers.gradleProperty("jsrMediaBaseUrl").getOrElse("").trim()
val stagingAuthEnabled = providers.gradleProperty("jsrStagingAuth").getOrElse("false").equals("true", ignoreCase = true)
for ((name, v) in listOf(
    "jsrTileBaseUrl" to tileBaseUrl,
    "jsrApiBaseUrl" to apiBaseUrlOverride,
    "jsrWsBaseUrl" to wsBaseUrlOverride,
    "jsrMediaBaseUrl" to mediaBaseUrlOverride,
)) {
    require(v.isEmpty() || Regex("(https?|wss?)://[^\\s\"\\\\]+").matches(v)) {
        "$name must be a valid http(s)/ws(s) URL without quotes, backslashes or spaces"
    }
}

android {
    namespace = "tech.jamshedpur.app"
    compileSdk {
        version = release(37) { minorApiLevel = 1 }
    }

    defaultConfig {
        applicationId = "tech.jamshedpur.app"
        minSdk = 24
        targetSdk = 36
        versionCode = 1
        versionName = "0.1.0"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        buildConfigField("String", "TILE_BASE_URL", "\"$tileBaseUrl\"")
        buildConfigField("boolean", "STAGING_AUTH", stagingAuthEnabled.toString())
    }

    buildFeatures {
        buildConfig = true
        compose = true
    }

    buildTypes {
        debug {
            val api = apiBaseUrlOverride.ifEmpty { "http://10.0.2.2:8080" }
            val ws = wsBaseUrlOverride.ifEmpty { "ws://10.0.2.2:8081" }
            val media = mediaBaseUrlOverride.ifEmpty { "http://10.0.2.2:8082" }
            buildConfigField("String", "API_BASE_URL", "\"$api\"")
            buildConfigField("String", "WS_BASE_URL", "\"$ws\"")
            buildConfigField("String", "MEDIA_BASE_URL", "\"$media\"")
        }
        release {
            val api = apiBaseUrlOverride.ifEmpty { "https://api.jamshedpur.tech" }
            val ws = wsBaseUrlOverride.ifEmpty { "wss://ws.jamshedpur.tech" }
            val media = mediaBaseUrlOverride.ifEmpty { "https://api.jamshedpur.tech" }
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro",
            )
            buildConfigField("String", "API_BASE_URL", "\"$api\"")
            buildConfigField("String", "WS_BASE_URL", "\"$ws\"")
            buildConfigField("String", "MEDIA_BASE_URL", "\"$media\"")
        }
    }

    lint {
        // Pure Compose ComponentActivity app with no androidx.fragment dependency.
        disable += "InvalidFragmentVersionForActivityResult"
    }

    splits.abi {
        // Dynamic feature bundles require a single base APK, including combined CI builds.
        isEnable = gradle.startParameter.taskNames.none { it.contains("bundle", ignoreCase = true) }
        reset()
        include("arm64-v8a", "x86_64")
    }
    // On-demand features require an unfiltered base resource output.
    if (!splits.abi.isEnable) dynamicFeatures += ":voiceFeature"
}

dependencies {
    implementation(project(":shared"))
    implementation(libs.ktor.core)
    implementation(project(":composeApp"))
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.process)
    implementation(libs.androidx.work.runtime.ktx)
    implementation(libs.androidx.core.splashscreen)
    implementation(libs.androidx.profileinstaller)
    implementation(libs.androidx.datastore.preferences)
    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)
    baselineProfile(project(":baselineprofile"))

    androidTestImplementation(libs.androidx.compose.ui.test.junit4)
    debugImplementation(libs.androidx.compose.ui.test.manifest)
    androidTestImplementation(libs.androidx.test.ext.junit)
    androidTestImplementation(libs.androidx.test.runner)
}
