package tech.jamshedpur.shared.db

import app.cash.sqldelight.db.SqlDriver
import app.cash.sqldelight.driver.native.NativeSqliteDriver

actual class DatabaseDriverFactory(private val name: String = "jsr.db") {
    actual fun createDriver(): SqlDriver = NativeSqliteDriver(
        schema = JsrDatabase.Schema,
        name = name,
        onConfiguration = { config ->
            // SQLiter defaults to WAL. Enable foreign keys for every connection.
            config.copy(extendedConfig = config.extendedConfig.copy(foreignKeyConstraints = true))
        },
    )
}
