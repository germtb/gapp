package dev.gapp

/** Canonical error codes returned by gapp servers in JSON error envelopes. */
enum class GappErrorCode {
    VALIDATION_ERROR,
    UNAUTHENTICATED,
    PERMISSION_DENIED,
    NOT_FOUND,
    ALREADY_EXISTS,
    RATE_LIMITED,
    UNAVAILABLE,
    INTERNAL,
    UNKNOWN;

    companion object {
        fun fromRaw(raw: String): GappErrorCode =
            entries.firstOrNull { it.name == raw } ?: UNKNOWN
    }
}

/** Structured RPC error decoded from a non-2xx gapp server response. */
class GappRpcException(
    val code: GappErrorCode,
    val rawCode: String,
    override val message: String,
    val httpStatus: Int,
    val details: Map<String, String> = emptyMap(),
) : Exception(message)

internal object GappErrorParser {
    fun parse(body: String, httpStatus: Int): GappRpcException {
        val trimmed = body.trim()
        if (trimmed.startsWith("{")) {
            val obj = parseFlatJsonObject(trimmed)
            val rawCode = obj["code"] as? String
            if (!rawCode.isNullOrEmpty()) {
                val message = (obj["message"] as? String) ?: "RPC failed ($httpStatus)"
                @Suppress("UNCHECKED_CAST")
                val details = (obj["details"] as? Map<String, String>) ?: emptyMap()
                return GappRpcException(
                    code = GappErrorCode.fromRaw(rawCode),
                    rawCode = rawCode,
                    message = message,
                    httpStatus = httpStatus,
                    details = details,
                )
            }
        }
        return GappRpcException(
            code = GappErrorCode.UNKNOWN,
            rawCode = "UNKNOWN",
            message = trimmed.ifEmpty { "HTTP $httpStatus" },
            httpStatus = httpStatus,
        )
    }

    // Minimal zero-dependency JSON parser for gapp's fixed error envelope: { code, message, details? }.
    private fun parseFlatJsonObject(src: String): Map<String, Any> {
        val result = LinkedHashMap<String, Any>()
        var i = 0
        fun skipWs() {
            while (i < src.length && src[i].isWhitespace()) i++
        }
        fun readString(): String? {
            skipWs()
            if (i >= src.length || src[i] != '"') return null
            i++
            val sb = StringBuilder()
            while (i < src.length) {
                val c = src[i++]
                when (c) {
                    '"' -> return sb.toString()
                    '\\' -> {
                        if (i >= src.length) return null
                        when (val esc = src[i++]) {
                            '"', '\\', '/' -> sb.append(esc)
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (i + 4 > src.length) return null
                                val code = src.substring(i, i + 4).toIntOrNull(16) ?: return null
                                sb.append(code.toChar())
                                i += 4
                            }
                            else -> sb.append(esc)
                        }
                    }
                    else -> sb.append(c)
                }
            }
            return null
        }
        fun readStringMap(): Map<String, String> {
            val map = LinkedHashMap<String, String>()
            if (i >= src.length || src[i] != '{') return map
            i++
            while (i < src.length) {
                skipWs()
                if (i < src.length && src[i] == '}') {
                    i++
                    return map
                }
                val k = readString() ?: return map
                skipWs()
                if (i >= src.length || src[i] != ':') return map
                i++
                val v = readString() ?: return map
                map[k] = v
                skipWs()
                if (i < src.length && src[i] == ',') i++
            }
            return map
        }
        fun skipValue() {
            skipWs()
            if (i >= src.length) return
            when (src[i]) {
                '"' -> readString()
                '{' -> {
                    var depth = 0
                    while (i < src.length) {
                        when (src[i]) {
                            '"' -> readString()
                            '{' -> { depth++; i++ }
                            '}' -> { depth--; i++; if (depth == 0) return }
                            else -> i++
                        }
                    }
                }
                '[' -> {
                    var depth = 0
                    while (i < src.length) {
                        when (src[i]) {
                            '"' -> readString()
                            '[' -> { depth++; i++ }
                            ']' -> { depth--; i++; if (depth == 0) return }
                            else -> i++
                        }
                    }
                }
                else -> while (i < src.length && src[i] != ',' && src[i] != '}') i++
            }
        }

        skipWs()
        if (i >= src.length || src[i] != '{') return result
        i++
        while (i < src.length) {
            skipWs()
            if (i < src.length && src[i] == '}') break
            val key = readString() ?: break
            skipWs()
            if (i >= src.length || src[i] != ':') break
            i++
            skipWs()
            if (i >= src.length) break
            when {
                src[i] == '"' -> readString()?.let { result[key] = it }
                key == "details" && src[i] == '{' -> result[key] = readStringMap()
                else -> skipValue()
            }
            skipWs()
            if (i < src.length && src[i] == ',') i++
        }
        return result
    }
}
