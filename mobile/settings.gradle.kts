pluginManagement {
    repositories {
        mavenCentral()
        google()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositories {
        mavenCentral()
        google()
    }
}

rootProject.name = "jamshedpur"
include(":shared", ":composeApp", ":androidApp", ":baselineprofile", ":benchmark", ":voiceFeature")
include(":mapEngine")
