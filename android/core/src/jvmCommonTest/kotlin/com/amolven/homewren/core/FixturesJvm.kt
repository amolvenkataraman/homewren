package com.amolven.homewren.core

actual fun readFixture(name: String): String =
    Recorded::class.java.getResource("/$name")!!.readText()
