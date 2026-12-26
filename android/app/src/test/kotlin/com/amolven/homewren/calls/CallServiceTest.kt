// SPDX-License-Identifier: AGPL-3.0-or-later
package com.amolven.homewren.calls

import android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_CAMERA
import android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
import android.content.pm.ServiceInfo.FOREGROUND_SERVICE_TYPE_PHONE_CALL
import org.junit.Assert.assertEquals
import org.junit.Test

class CallServiceTest {
    @Test
    fun `there is always a type left that needs neither microphone nor camera`() {
        val phone = FOREGROUND_SERVICE_TYPE_PHONE_CALL
        val mic = FOREGROUND_SERVICE_TYPE_MICROPHONE
        val camera = FOREGROUND_SERVICE_TYPE_CAMERA
        assertEquals(listOf(phone or mic or camera, mic or camera, phone), CallService.attempts(phone or mic or camera))
        assertEquals(listOf(phone), CallService.attempts(phone))
    }
}
