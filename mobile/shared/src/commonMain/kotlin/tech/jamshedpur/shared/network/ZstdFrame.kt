package tech.jamshedpur.shared.network

// RFC 8878, section 3.1. HTTP zstd uses independent, dictionary-free frames.
private val literalTable = FseTable(6, intArrayOf(
    4, 3, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 3, 2, 1, 1, 1, 1, 1, -1, -1, -1, -1,
))
private val offsetTable = FseTable(5, IntArray(29) { when (it) {
    in 6..8 -> 2
    in 24..28 -> -1
    else -> 1
} })
private val matchTable = FseTable(6, IntArray(53) { when (it) {
    1 -> 4
    2 -> 3
    in 3..8 -> 2
    in 46..52 -> -1
    else -> 1
} })

private class LengthCodes(first: Int, direct: Int, vararg widths: Int) {
    val extra = IntArray(direct) + widths
    val base = IntArray(extra.size)
    init {
        base[0] = first
        for (i in 1 until extra.size) base[i] = base[i - 1] + (1 shl extra[i - 1])
    }
    fun read(code: Int, bits: Bits) = base[code] + bits.take(extra[code])
}

private val literals = LengthCodes(0, 16, 1, 1, 1, 1, 2, 2, 3, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)
private val matches = LengthCodes(3, 32, 1, 1, 1, 1, 2, 2, 3, 3, 4, 4, 5, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)

/** Decodes a single dictionary-free frame. Skippable and concatenated frames are unsupported. */
internal class ZstdFrame(bytes: ByteArray) {
    private val input = ZstdInput(bytes)
    private var output = ByteArray(0)
    private var size = 0
    private val recent = intArrayOf(1, 4, 8)
    private var tree: Huffman? = null
    private var ll: FseTable? = null
    private var ml: FseTable? = null
    private var of: FseTable? = null

    fun decode(): ByteArray = with(input) {
        require(little(4) == 0xfd2fb528.toInt())
        val flags = byte()
        require(flags and 11 == 0)
        val single = flags and 32 != 0
        if (!single) byte() // Window descriptor. The entire bounded history is retained.
        val expected = when (flags shr 6) {
            0 -> if (single) byte() else null
            1 -> little(2) + 256
            2 -> little(4)
            else -> little(4).also { require(little(4) == 0) }
        }
        require(expected == null || expected in 0..MAX_RESPONSE)
        do {
            val header = little(3)
            val length = header shr 3
            require(length <= 131072)
            val start = size
            val type = (header shr 1) and 3
            val payloadSize = if (type == 1) 1 else length
            require(payloadSize <= data.size - offset) { "Truncated Zstd block" }
            when (type) {
                0 -> {
                    append(data, offset, length)
                    offset += length
                }
                1 -> append(ByteArray(length).apply { fill(byte().toByte()) }, 0, length)
                2 -> compressed(offset + length)
                else -> error("Reserved Zstd block type")
            }
            require(size - start <= 131072)
        } while (header and 1 == 0)
        require(expected == null || size == expected)
        if (flags and 4 != 0) little(4) // Skip optional content checksum.
        require(offset == data.size)
        if (size == output.size) output else output.copyOf(size)
    }

    private fun reserve(length: Int) {
        require(length >= 0 && length <= MAX_RESPONSE - size)
        if (size + length > output.size) {
            output = output.copyOf(minOf(MAX_RESPONSE, maxOf(4096, output.size * 2, size + length)))
        }
    }

    private fun append(bytes: ByteArray, start: Int, length: Int) {
        reserve(length)
        bytes.copyInto(output, size, start, start + length)
        size += length
    }

    private fun readLiterals(): ByteArray = with(input) {
        val first = byte()
        val kind = first and 3
        val format = (first shr 2) and 3
        if (kind < 2) {
            val length = when (format) {
                1 -> (first shr 4) + (byte() shl 4)
                3 -> (first shr 4) + (little(2) shl 4)
                else -> first shr 3
            }
            require(length <= 131072)
            if (kind == 1) return ByteArray(length).also { it.fill(byte().toByte()) }
            return data.copyOfRange(offset, offset + length).also { offset += length }
        }
        val width = when (format) { 2 -> 14; 3 -> 18; else -> 10 }
        val header = (first shr 4).toLong() or ((little((width * 2 - 4) / 8).toLong() and 0xffffffffL) shl 4)
        val length = header.toInt() and ((1 shl width) - 1)
        require(length <= 131072)
        val end = offset + (header shr width).toInt()
        if (kind == 2) tree = huffman()
        val result = ByteArray(length)
        val streams = if (format == 0) 1 else 4
        val sizes = IntArray(streams - 1) { little(2) }
        val chunk = (length + streams - 1) / streams
        for (i in 0 until streams) {
            val next = if (i == sizes.size) end else offset + sizes[i]
            require(next in (offset + 1)..end)
            checkNotNull(tree).decode(Bits(data, offset, next, true), result, i * chunk, minOf(length, (i + 1) * chunk))
            offset = next
        }
        result
    }

    private fun select(mode: Int, default: FseTable, previous: FseTable?, alphabet: Int): FseTable =
        when (mode and 3) {
            0 -> default
            1 -> FseTable(0, IntArray(alphabet).also { it[input.byte()] = 1 })
            2 -> input.table(if (alphabet == 32) 8 else 9, alphabet)
            else -> checkNotNull(previous)
        }

    private fun compressed(end: Int) = with(input) {
        val raw = readLiterals()
        var consumed = 0
        val count = when (val n = byte()) {
            255 -> little(2) + 0x7f00
            in 128..254 -> ((n - 128) shl 8) + byte()
            else -> n
        }
        if (count != 0) {
            val mode = byte()
            require(mode and 3 == 0)
            val l = select(mode shr 6, literalTable, ll, 36).also { ll = it }
            val o = select(mode shr 4, offsetTable, of, 32).also { of = it }
            val m = select(mode shr 2, matchTable, ml, 53).also { ml = it }
            require(offset < end)
            val bits = Bits(data, offset, end, true)
            var ls = bits.take(l.log)
            var os = bits.take(o.log)
            var ms = bits.take(m.log)
            repeat(count) { index ->
                val width = o.symbol[os]
                val value = (1 shl width) + bits.take(width)
                val match = matches.read(m.symbol[ms], bits)
                val literal = literals.read(l.symbol[ls], bits)
                append(raw, consumed, literal)
                consumed += literal
                val distance = distance(value, literal == 0)
                require(distance in 1..size)
                reserve(match)
                repeat(match) {
                    output[size] = output[size - distance]
                    size++
                }
                if (index + 1 < count) {
                    ls = l.advance(ls, bits)
                    ms = m.advance(ms, bits)
                    os = o.advance(os, bits)
                }
            }
            require(bits.remaining == 0)
            offset = end
        }
        require(offset == end)
        append(raw, consumed, raw.size - consumed)
    }

    private fun distance(value: Int, noLiterals: Boolean): Int {
        val repeat = if (value > 3) 0 else if (noLiterals) value + 1 else value
        val d = when (repeat) {
            0 -> value - 3
            4 -> recent[0] - 1
            else -> recent[repeat - 1]
        }
        if (repeat != 1) {
            if (repeat != 2) recent[2] = recent[1]
            recent[1] = recent[0]
            recent[0] = d
        }
        return d
    }
}
