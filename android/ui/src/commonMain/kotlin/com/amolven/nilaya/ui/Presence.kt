package com.amolven.nilaya.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathOperation
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** What a presence indicator shows (the design's five shapes). */
enum class NPresence { Online, Mobile, Away, Dnd, Offline }

/**
 * The presence indicator on an avatar's bottom-end corner, on a cut-out ring of the colour behind it ([ring]):
 *
 * - online: a filled blue disc;
 * - on phone: a small portrait phone in the same blue (its screen cut out);
 * - away: a violet crescent;
 * - do not disturb: a disc in the text colour with a horizontal bar cut out;
 * - offline: a hollow ring in the muted colour.
 *
 * The shape says it as much as the colour does, and no lock colour is used. It isn't announced by itself: the avatar's
 * description says it ("Bob, away"). [size] is the disc's diameter; the ring adds [ringWidth] all round.
 */
@Composable
fun NPresenceDot(
    state: NPresence,
    modifier: Modifier = Modifier,
    size: Dp = 12.dp,
    ring: Color = Nilaya.colors.bg,
    ringWidth: Dp = 2.dp,
) {
    val c = Nilaya.colors
    val tall = state == NPresence.Mobile
    val w = size + ringWidth * 2
    val h = if (tall) size * 1.4f + ringWidth * 2 else w
    Canvas(modifier.size(w, h)) {
        val rw = ringWidth.toPx()
        val d = size.toPx()
        when (state) {
            NPresence.Mobile -> drawPhone(c.presenceOnline, ring, rw, d)
            else -> {
                val center = Offset(this.size.width / 2, this.size.height / 2)
                drawCircle(ring, radius = d / 2 + rw, center = center)
                val r = d / 2
                val disc = Path().apply { addOval(Rect(center, r)) }
                when (state) {
                    NPresence.Online -> drawPath(disc, c.presenceOnline)
                    NPresence.Away -> {
                        // The bite out of the top-start: a circle 0.75 of the disc, shifted up and left.
                        val bite = Path().apply { addOval(Rect(Offset(center.x - r * 0.55f, center.y - r * 0.55f), r * 0.75f)) }
                        drawPath(Path.combine(PathOperation.Difference, disc, bite), c.presenceAway)
                    }
                    NPresence.Dnd -> {
                        val bw = d * 0.62f
                        val bh = (d * 0.22f).coerceAtLeast(1.5f * density)
                        val bar = Path().apply {
                            addRoundRect(RoundRect(Rect(Offset(center.x - bw / 2, center.y - bh / 2), Size(bw, bh)), CornerRadius(bh / 2)))
                        }
                        drawPath(Path.combine(PathOperation.Difference, disc, bar), c.fg)
                    }
                    NPresence.Offline -> {
                        val hole = Path().apply { addOval(Rect(center, r * 0.5f)) }
                        drawPath(Path.combine(PathOperation.Difference, disc, hole), c.muted)
                    }
                    NPresence.Mobile -> Unit
                }
            }
        }
    }
}

/** A portrait phone in [color], on a rounded ring of [ring], its screen cut out (a chin left at the bottom). */
private fun DrawScope.drawPhone(color: Color, ring: Color, rw: Float, d: Float) {
    val pw = d * 0.78f
    val ph = d * 1.4f
    val left = (size.width - pw) / 2
    val top = (size.height - ph) / 2
    val corner = pw * 0.24f
    drawRoundRect(ring, topLeft = Offset(left - rw, top - rw), size = Size(pw + 2 * rw, ph + 2 * rw), cornerRadius = CornerRadius(corner + rw))
    val body = Path().apply { addRoundRect(RoundRect(Rect(Offset(left, top), Size(pw, ph)), CornerRadius(corner))) }
    val side = pw * 0.2f
    val screen = Path().apply {
        addRoundRect(RoundRect(Rect(Offset(left + side, top + ph * 0.13f), Size(pw - 2 * side, ph * 0.62f)), CornerRadius(side * 0.4f)))
    }
    drawPath(Path.combine(PathOperation.Difference, body, screen), color)
}

/** The indicator's size for an avatar of [avatar]: about 30 % of it, 8–22 dp. */
fun presenceSizeFor(avatar: Dp): Dp = (avatar * 0.3f).coerceIn(8.dp, 22.dp)
