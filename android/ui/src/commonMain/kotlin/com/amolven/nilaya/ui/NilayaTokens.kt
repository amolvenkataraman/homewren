// The HFCP mobile design's tokens (mobile-design/SPEC.md §2). The names on the left are the design's roles.
package com.amolven.nilaya.ui

import androidx.compose.runtime.Immutable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

@Immutable
data class NilayaColors(
    /** bg: the screen. */
    val bg: Color,
    /** sf: cards, fields. */
    val surface: Color,
    /** sf2: the search field, the composer's field, chips, the day divider. */
    val surface2: Color,
    /** sf3: pressed, a reply quote, a switch track that's off. */
    val surface3: Color,
    /** Sheets, dialogs, menus. */
    val sheet: Color,
    /** fg: text. */
    val fg: Color,
    /** fg2: secondary text. */
    val muted: Color,
    /** olv: dividers, card borders. */
    val border: Color,
    /** ol: field borders, switch outlines. */
    val borderStrong: Color,
    /** ac. */
    val accent: Color,
    /** onac. */
    val accentFg: Color,
    /** acc: the accent container (tonal buttons, selected things). */
    val accentSoft: Color,
    /** onacc. */
    val onAccentSoft: Color,
    /** err: error text and icons. */
    val danger: Color,
    /** errc. */
    val errorContainer: Color,
    /** The danger button's fill (with [dangerFg]). */
    val dangerFill: Color,
    val dangerFg: Color,
    /** warnc / onwarnc: warning cards. */
    val warnContainer: Color,
    val warning: Color,
    /** Good news in text: the secure lock's colour. */
    val success: Color,
    val bubbleOut: Color,
    val onBubbleOut: Color,
    /**
     * Your bubbles in a chat that leaves the household's trust (lock level platform, middleman or compromised): a
     * low-chroma step of the accent's hue, as iMessage's blue and green but toned down (chat marks, SPEC §3).
     */
    val bubbleOutMuted: Color,
    val onBubbleOutMuted: Color,
    /**
     * Your bubbles in a chat that's still secure (Local only, Secure) but loses features, e.g. an older server: a
     * slight step off the accent, between it and [bubbleOutMuted] (chat marks, the owner's three tones).
     */
    val bubbleOutReduced: Color,
    val onBubbleOutReduced: Color,
    val bubbleIn: Color,
    /** The incoming bubble's border (light only); transparent in dark. */
    val bubbleInBorder: Color,
    /** The reply quote inside an outgoing bubble. */
    val quoteOut: Color,
    /** Skeleton blocks while loading. */
    val skeleton: Color,
    /**
     * Presence (avatar indicator): online and on-phone in green (owner, told apart from the lock greens by shape), away in violet; not otherwise a lock colour (yellow,
     * amber, red). Do not disturb uses [fg], offline [muted]. Each at least 3:1 on [bg] and [surface].
     */
    val presenceOnline: Color,
    val presenceAway: Color,
    val dark: Boolean,
)

object NilayaTokens {
    val Light = NilayaColors(
        bg = Color(0xFFFFFFFF),
        surface = Color(0xFFFFFFFF),
        surface2 = Color(0xFFF3F4F7),
        surface3 = Color(0xFFE1E4EA),
        sheet = Color(0xFFFFFFFF),
        fg = Color(0xFF0F1115),
        muted = Color(0xFF5B6270),
        border = Color(0xFFE1E4EA),
        borderStrong = Color(0xFF7D8594),
        accent = Color(0xFF2563EB),
        accentFg = Color(0xFFFFFFFF),
        accentSoft = Color(0xFFDBE7FD),
        onAccentSoft = Color(0xFF1D4ED8),
        danger = Color(0xFFB3261E),
        errorContainer = Color(0xFFF9DEDC),
        dangerFill = Color(0xFFC0352B),
        dangerFg = Color(0xFFFFFFFF),
        warnContainer = Color(0xFFFDE3BF),
        warning = Color(0xFF8A3C00),
        success = Color(0xFF1F6040),
        bubbleOut = Color(0xFF2563EB),
        onBubbleOut = Color(0xFFFFFFFF),
        bubbleOutMuted = Color(0xFF4F5E80),
        onBubbleOutMuted = Color(0xFFFFFFFF),
        bubbleOutReduced = Color(0xFF3C62B4),
        onBubbleOutReduced = Color(0xFFFFFFFF),
        bubbleIn = Color(0xFFE9EBF0),
        bubbleInBorder = Color(0x00000000),
        quoteOut = Color(0x29FFFFFF),
        skeleton = Color(0xFFE1E4EA),
        presenceOnline = Color(0xFF1A8A3E),
        presenceAway = Color(0xFF7C3AED),
        dark = false,
    )

    val Dark = NilayaColors(
        bg = Color(0xFF0F1115),
        surface = Color(0xFF15181D),
        surface2 = Color(0xFF1D2128),
        surface3 = Color(0xFF242932),
        sheet = Color(0xFF15181D),
        fg = Color(0xFFE9EBEF),
        muted = Color(0xFF9AA2AE),
        border = Color(0xFF272C35),
        borderStrong = Color(0xFF5A6270),
        accent = Color(0xFF3B74F0),
        accentFg = Color(0xFFFFFFFF),
        accentSoft = Color(0xFF1A2A4A),
        onAccentSoft = Color(0xFF8DB4FF),
        danger = Color(0xFFF37C71),
        errorContainer = Color(0xFF3A2326),
        dangerFill = Color(0xFFC0352B),
        dangerFg = Color(0xFFFFFFFF),
        warnContainer = Color(0xFF3D3017),
        warning = Color(0xFFFDB05A),
        success = Color(0xFF6FCF97),
        bubbleOut = Color(0xFF2563EB),
        onBubbleOut = Color(0xFFFFFFFF),
        bubbleOutMuted = Color(0xFF3A4763),
        onBubbleOutMuted = Color(0xFFE9EBEF),
        bubbleOutReduced = Color(0xFF375DAE),
        onBubbleOutReduced = Color(0xFFFFFFFF),
        bubbleIn = Color(0xFF242932),
        bubbleInBorder = Color(0x00000000),
        quoteOut = Color(0x29FFFFFF),
        skeleton = Color(0xFF242932),
        presenceOnline = Color(0xFF4CC27A),
        presenceAway = Color(0xFFA78BFA),
        dark = true,
    )

    /** Cards, menus, the FAB, call tiles. */
    val Radius = 16.dp
    /** Fields, banners, inline notices, thumbnails. */
    val RadiusSm = 12.dp
}

/** The five lock levels' colours (§2.2): the best and worst are solid, the three between tinted. */
enum class NLockTone(private val dark: Pair<Long, Long>, private val light: Pair<Long, Long>) {
    Local(0xFF1E7A4C to 0xFFFFFFFF, 0xFF1E7A4C to 0xFFFFFFFF),
    Secure(0xFF1F322E to 0xFF6FCF97, 0xFFD3E0DC to 0xFF1F6040),
    Platform(0xFF373415 to 0xFFF0D43A, 0xFFFBF0A6 to 0xFF574A00),
    Middleman(0xFF3D3017 to 0xFFFDB05A, 0xFFFDE3BF to 0xFF8A3C00),
    Compromised(0xFFC0352B to 0xFFFFFFFF, 0xFFC0352B to 0xFFFFFFFF),
    /** Not a lock level: a neutral state in a lock's place (Offline, Checking). */
    Neutral(0xFF1D2128 to 0xFF9AA2AE, 0xFFF3F4F7 to 0xFF5B6270),
    ;

    fun bg(dark: Boolean) = Color(if (dark) this.dark.first else light.first)
    fun fg(dark: Boolean) = Color(if (dark) this.dark.second else light.second)
}

/**
 * Avatar colours (§2.3): mid-tones that keep white initials at 5:1 or better, and never green, amber or red (those are
 * the locks'). A name or id hashes into the list; the demo cast has fixed ones.
 */
object NAvatarColors {
    val palette = listOf(0xFF0F6D77, 0xFF2F5FB3, 0xFF7B3FA0, 0xFF8A5A2B, 0xFFA8386A, 0xFF4A5A6E, 0xFF5146A8, 0xFF1F7590).map { Color(it) }
    private val cast = mapOf(
        "alice" to 0, "bob" to 1, "charlie" to 2, "dave" to 3, "erin" to 4, "frank" to 5, "grace" to 6, "family" to 7,
    )

    /** The colour for [key] (a stable user id or address; a name for the demo cast). */
    fun of(key: String): Color {
        val k = key.substringBefore('@').substringBefore(' ').lowercase().removePrefix("u_")
        cast[k]?.let { return palette[it] }
        var h = 0
        for (ch in key) h = h * 31 + ch.code
        return palette[((h % palette.size) + palette.size) % palette.size]
    }

    /** Initials: the first letters of the first two words; for an address, of its local part. "Grace's house" → GH. Of a phone number, its last two digits. */
    fun initials(name: String): String {
        if (Regex("\\+\\d[\\d ]+").matches(name)) return name.takeLast(2)
        val n = if ('@' in name) name.substringBefore('@') else name
        val words = n.replace(Regex("'s\\b"), "").split(Regex("\\s+")).filter { it.isNotBlank() }
        val s = when {
            words.isEmpty() -> "?"
            words.size == 1 -> words[0].take(1)
            else -> words[0].take(1) + words[1].take(1)
        }
        return s.uppercase()
    }
}

/** The colours with your bubbles toned down, for a chat whose lock is platform, middleman or compromised. */
fun NilayaColors.mutedBubbles(): NilayaColors = copy(bubbleOut = bubbleOutMuted, onBubbleOut = onBubbleOutMuted)

/** The colours with your bubbles slightly discoloured, for a chat that's still secure but loses features. */
fun NilayaColors.reducedBubbles(): NilayaColors = copy(bubbleOut = bubbleOutReduced, onBubbleOut = onBubbleOutReduced)
