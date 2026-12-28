package tech.jamshedpur.shared.network

// RFC 8878 sections 4.1 and 4.2. Table descriptions are read forwards,
// while entropy-coded payloads run backwards from a one-bit end marker.
internal class Bits(private val bytes: ByteArray, start: Int, end: Int, private val reverse: Boolean) {
    private val first = start * 8
    private val limit = end * 8
    var position = if (reverse) {
        val marker = bytes[end - 1].toInt() and 255
        require(marker != 0)
        limit - 8 + marker.highestBit()
    } else first
        private set

    fun take(count: Int): Int {
        require(count in 0..30)
        if (reverse) position -= count
        require(position >= first && position + count <= limit)
        var value = 0
        var consumed = 0
        while (consumed < count) {
            val bit = position + consumed
            val n = minOf(count - consumed, 8 - bit % 8)
            val chunk = bytes[bit / 8].toInt() ushr (bit % 8)
            value = value or ((chunk and ((1 shl n) - 1)) shl consumed)
            consumed += n
        }
        if (!reverse) position += count
        return value
    }

    val remaining get() = position - first
}

internal fun Int.highestBit() = 31 - countLeadingZeroBits()

internal class FseTable(val log: Int, counts: IntArray) {
    private val size = 1 shl log
    val symbol = IntArray(size)
    private val width = IntArray(size)
    private val base = IntArray(size)

    init {
        var high = size - 1
        for (i in counts.indices) if (counts[i] == -1) symbol[high--] = i
        val step = (size shr 1) + (size shr 3) + 3
        var slot = 0
        for (i in counts.indices) {
            repeat(maxOf(0, counts[i])) {
                symbol[slot] = i
                do { slot = (slot + step) and (size - 1) } while (slot > high)
            }
        }
        val next = IntArray(counts.size) { maxOf(1, counts[it]) }
        for (i in symbol.indices) {
            val state = next[symbol[i]]++
            width[i] = log - state.highestBit()
            base[i] = (state shl width[i]) - size
        }
    }

    fun advance(state: Int, bits: Bits): Int = base[state] + bits.take(width[state])
    fun finished(state: Int, bits: Bits) = width[state] > bits.remaining
}

internal class ZstdInput(val data: ByteArray, var offset: Int = 0) {
    fun byte(): Int {
        require(offset in data.indices) { "Truncated Zstd frame" }
        return data[offset++].toInt() and 255
    }

    fun little(n: Int): Int {
        var result = 0
        repeat(n) { result = result or (byte() shl (8 * it)) }
        return result
    }

    fun table(maxLog: Int, alphabet: Int): FseTable {
        val bits = Bits(data, offset, data.size, false)
        val log = bits.take(4) + 5
        require(log <= maxLog)
        val counts = IntArray(alphabet)
        var left = 1 shl log
        var index = 0
        while (left > 0) {
            val width = (left + 1).highestBit()
            val threshold = (2 shl width) - left - 2
            val low = bits.take(width)
            val value = when {
                low < threshold || bits.take(1) == 0 -> low
                else -> low + (1 shl width) - threshold
            } - 1
            counts[index++] = value
            left -= kotlin.math.abs(value)
            if (value == 0) {
                do {
                    val skip = bits.take(2)
                    index += skip
                } while (skip == 3)
            }
        }
        offset = (bits.position + 7) / 8
        return FseTable(log, counts)
    }

    fun huffman(): Huffman {
        val header = byte()
        val weights = IntArray(256)
        var count = 0
        if (header >= 128) {
            count = header - 127
            for (i in 0 until count step 2) {
                val pair = byte()
                weights[i] = pair shr 4
                weights[i + 1] = pair and 15
            }
        } else {
            val end = offset + header
            val table = table(6, 12)
            val bits = Bits(data, offset, end, true)
            var a = bits.take(table.log)
            var b = bits.take(table.log)
            while (true) {
                weights[count++] = table.symbol[a]
                if (table.finished(a, bits)) {
                    weights[count++] = table.symbol[b]
                    break
                }
                val next = table.advance(a, bits)
                a = b
                b = next
            }
            offset = end
        }
        return Huffman(weights, count)
    }
}

internal class Huffman(weights: IntArray, count: Int) {
    private val codes = IntArray(4096) { -1 }

    init {
        val sum = (0 until count).sumOf { (1 shl weights[it]) shr 1 }
        val depth = sum.highestBit() + 1
        require(depth in 1..11)
        val rest = (1 shl depth) - sum
        require(rest.countOneBits() == 1)
        weights[count] = rest.highestBit() + 1
        var code = 0
        for (weight in 1..depth) {
            val length = depth + 1 - weight
            for (i in 0..count) if (weights[i] == weight) {
                codes[(1 shl length) + (code shr (weight - 1))] = i
                code += 1 shl (weight - 1)
            }
        }
        require(code == 1 shl depth)
    }

    fun decode(bits: Bits, output: ByteArray, start: Int, end: Int) {
        for (i in start until end) {
            var node = 1
            do { node = node * 2 + bits.take(1) } while (codes[node] < 0)
            output[i] = codes[node].toByte()
        }
        require(bits.remaining == 0)
    }
}
