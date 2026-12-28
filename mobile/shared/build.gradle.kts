plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.android.kmp)
    alias(libs.plugins.wire)
    alias(libs.plugins.sqldelight)
}

kotlin {
    android {
        namespace = "tech.jamshedpur.shared"
        compileSdk {
            version = release(37) { minorApiLevel = 1 }
        }
        minSdk = 23
    }
    jvm()
    iosArm64()
    iosSimulatorArm64()

    sourceSets {
        commonMain.dependencies {
            api(libs.wire.runtime)
            implementation(libs.sqldelight.runtime)
            implementation(libs.coroutines.core)
            implementation(libs.ktor.core)
            implementation(libs.ktor.websockets)
        }
        androidMain.dependencies {
            implementation(libs.ktor.okhttp)
            implementation(libs.sqldelight.android)
        }
        jvmMain.dependencies {
            implementation(libs.ktor.okhttp)
            implementation(libs.sqldelight.jvm)
        }
        iosMain.dependencies {
            implementation(libs.ktor.darwin)
            implementation(libs.sqldelight.native)
        }
        commonTest.dependencies {
            implementation(kotlin("test"))
            implementation(libs.coroutines.test)
            implementation(libs.turbine)
            implementation(libs.ktor.mock)
        }
    }
}

wire {
    sourcePath {
        srcDir("../../proto")
        include("jsr/v1/*.proto")
    }
    kotlin {}
}

sqldelight {
    databases {
        create("JsrDatabase") {
            dialect("app.cash.sqldelight:sqlite-3-24-dialect:2.4.1")
            packageName.set("tech.jamshedpur.shared.db")
            verifyMigrations.set(true)
            schemaOutputDirectory.set(layout.projectDirectory.dir("src/commonMain/sqldelight/tech/jamshedpur/shared/db/databases"))
        }
    }
}
