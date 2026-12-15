package com.amolven.nilaya.ui

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.IndicationNodeFactory
import androidx.compose.foundation.interaction.FocusInteraction
import androidx.compose.foundation.interaction.InteractionSource
import androidx.compose.foundation.interaction.PressInteraction
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.drawscope.ContentDrawScope
import androidx.compose.ui.node.CompositionLocalConsumerModifierNode
import androidx.compose.ui.node.DelegatableNode
import androidx.compose.ui.node.DrawModifierNode
import androidx.compose.ui.node.currentValueOf
import kotlinx.coroutines.launch

/**
 * How anything tappable answers a touch: a quick wash of the text colour over it (the web app's `bg-overlay` on
 * hover), clipped to the control's shape by the clip before it. Without this, Compose falls back to its debug
 * indication, a flat 30% black rectangle. Keyboard focus shows the same wash, lighter.
 */
object NilayaPress : IndicationNodeFactory {
    override fun create(interactionSource: InteractionSource): DelegatableNode = PressNode(interactionSource)
    override fun equals(other: Any?): Boolean = other === this
    override fun hashCode(): Int = 7
}

private class PressNode(private val source: InteractionSource) : Modifier.Node(), DrawModifierNode, CompositionLocalConsumerModifierNode {
    private val amount = Animatable(0f)

    override fun onAttach() {
        coroutineScope.launch {
            val presses = mutableListOf<PressInteraction.Press>()
            var focused = false
            source.interactions.collect { i ->
                when (i) {
                    is PressInteraction.Press -> presses += i
                    is PressInteraction.Release -> presses -= i.press
                    is PressInteraction.Cancel -> presses -= i.press
                    is FocusInteraction.Focus -> focused = true
                    is FocusInteraction.Unfocus -> focused = false
                }
                val target = when {
                    presses.isNotEmpty() -> 1f
                    focused -> 0.6f
                    else -> 0f
                }
                launch { amount.animateTo(target, tween(if (target > amount.value) 60 else 220)) }
            }
        }
    }

    override fun ContentDrawScope.draw() {
        drawContent()
        val a = amount.value
        if (a > 0f) drawRect(currentValueOf(LocalNilayaColors).fg.copy(alpha = 0.10f * a))
    }
}
