package tech.jamshedpur.shared.db

import android.content.Context
import androidx.sqlite.db.SupportSQLiteDatabase
import app.cash.sqldelight.db.SqlDriver
import app.cash.sqldelight.driver.android.AndroidSqliteDriver

actual class DatabaseDriverFactory(context: Context, private val name: String = "jsr.db") {
    private val appContext = context.applicationContext

    actual fun createDriver(): SqlDriver = AndroidSqliteDriver(
        schema = JsrDatabase.Schema,
        context = appContext,
        name = name,
        callback = object : AndroidSqliteDriver.Callback(JsrDatabase.Schema) {
            override fun onConfigure(db: SupportSQLiteDatabase) {
                super.onConfigure(db)
                // Apply journal_mode=WAL and foreign_keys=ON to the Android connection pool.
                check(db.enableWriteAheadLogging())
                db.setForeignKeyConstraintsEnabled(true)
            }
        },
    )
}
