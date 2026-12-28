package tech.jamshedpur.shared.db

import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class MessageOrderingTest {
    @Test
    fun pendingMessageLeadsFirstPageUntilReconciled() {
        val driver = DatabaseDriverFactory().createDriver()
        try {
            val queries = JsrDatabase(driver).jsrQueries
            val epoch = 1767225600000L
            val now = epoch + 86_400_000L
            val earlierId = ((now - epoch - 1) shl 22) or 1L
            val confirmedId = ((now - epoch) shl 22) or 2L

            fun created(id: Long, author: Long, nonce: String, time: Long) {
                queries.reconcileCreated(
                    id, 1, author, "user", "User", null, 0, nonce, "body",
                    null, null, null, time, null, 0,
                )
            }

            fun newest() = queries.observeMessages(1, 1, 0).executeAsOne()

            queries.upsertCommunity("city", "City", "", null, 1, "code", 1, 1, "City", 1, now, 1)
            queries.upsertChannel(1, "chat", "", 1, 0, 0, 0, 0, 0, 0, 1)
            created(earlierId, 1, "earlier", now - 1)
            assertEquals(earlierId, newest().sort_key)

            queries.insertOptimistic(1, 1, "user", "User", null, 0, "mine", "hi", null, null, now)
            val pending = newest()
            assertEquals("mine", pending.client_nonce)
            assertEquals(((now - epoch) shl 22) or 0x3FFFFFL, pending.sort_key)

            created(confirmedId, 2, "mine", now)
            assertNull(newest().server_id)
            created(confirmedId, 1, "mine", now)
            assertEquals(pending.local_id, newest().local_id)
            assertEquals(confirmedId, newest().sort_key)

            queries.insertOptimistic(1, 1, "user", "User", null, 0, "next", "hi", null, null, now)
            queries.reconcileAck(confirmedId + 1, now, 1, "next")
            assertEquals(confirmedId + 1, newest().sort_key)
        } finally {
            driver.close()
        }
    }
}
