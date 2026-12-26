package com.amolven.homewren.core.text

import com.amolven.homewren.core.JavaDateNames
import java.util.Locale

actual fun systemDateNames(): DateNames = JavaDateNames(Locale.getDefault())
