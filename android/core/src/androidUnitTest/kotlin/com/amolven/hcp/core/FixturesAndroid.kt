package com.amolven.hcp.core

actual fun readFixture(name: String): String =
    Recorded::class.java.getResource("/$name")!!.readText()
