package dev.getorbyte.orbyte

import kotlinx.serialization.decodeFromString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

class LogicTest {
    @Test
    fun versionsOrderNumerically() {
        assertTrue(Updater.newer("0.3.10", "0.3.9"))
        assertTrue(Updater.newer("v1.0.0", "0.9.9"))
        assertFalse(Updater.newer("0.3.4", "0.3.4"))
        assertFalse(Updater.newer("0.3.3", "0.3.4"))
        assertTrue(Updater.newer("0.3.4", "0.3.4-rc1"))
        assertFalse(Updater.newer("0.3.4-rc1", "0.3.4"))
    }

    @Test
    fun decodesWhatTheComputerSends() {
        val raw = """{"needs":[{"kind":"permission","id":"s1","name":"Ada","role":"dev","text":"Wants to use Bash: go test","at":"2026-12-01T10:00:00.5Z","options":null,"future":1}],
            "crew":[{"id":"s1","name":"Ada","role":"dev","status":"needs_input","needs":true,"pr":{"number":4,"title":"t","url":"u","provider":"gitlab","ci":"passing"}}],"host":"mac"}"""
        val s = Api.json.decodeFromString<CrewState>(raw)
        assertEquals("permission:s1", s.needs[0].key)
        assertEquals(emptyList<String>(), s.needs[0].options)
        assertEquals("!4", s.crew[0].pr?.ref)
        val pr = Api.json.decodeFromString<PRItem>("""{"number":1,"state":"open","ci":"failing","url":"x"}""")
        assertEquals(PRItem.Stage.Fixing, pr.stage)
    }

    @Test
    fun agoReadsGoTimes() {
        val now = Instant.parse("2026-12-01T12:00:00Z")
        assertEquals("2h ago", ago("2026-12-01T09:59:59.123456789Z", now))
        assertEquals("", ago("0001-01-01T00:00:00Z", now))
        assertEquals("", ago(null, now))
    }
}
