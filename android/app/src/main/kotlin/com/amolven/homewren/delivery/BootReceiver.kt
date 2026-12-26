package com.amolven.homewren.delivery

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** After the phone starts (and after an app update), starts background delivery if it is on and someone is signed in. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED || intent.action == Intent.ACTION_MY_PACKAGE_REPLACED) {
            Delivery.update(context)
        }
    }
}
