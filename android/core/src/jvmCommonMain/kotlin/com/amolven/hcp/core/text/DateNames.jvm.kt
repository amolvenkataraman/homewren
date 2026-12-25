package com.amolven.hcp.core.text

import com.amolven.hcp.core.JavaDateNames
import java.util.Locale

actual fun systemDateNames(): DateNames = JavaDateNames(Locale.getDefault())
