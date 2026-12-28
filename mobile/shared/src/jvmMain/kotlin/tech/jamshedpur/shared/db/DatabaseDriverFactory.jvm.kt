package tech.jamshedpur.shared.db

import app.cash.sqldelight.db.SqlDriver
import app.cash.sqldelight.driver.jdbc.sqlite.JdbcSqliteDriver
import java.util.Properties

/** Omit the path for an isolated in-memory database. SQLite only supports WAL on disk. */
actual class DatabaseDriverFactory(private val path: String? = null) {
    actual fun createDriver(): SqlDriver = JdbcSqliteDriver(
        url = path?.let { "jdbc:sqlite:$it" } ?: JdbcSqliteDriver.IN_MEMORY,
        properties = Properties().apply {
            setProperty("foreign_keys", "ON")
            if (path != null) setProperty("journal_mode", "WAL")
        },
        schema = JsrDatabase.Schema,
    )
}
