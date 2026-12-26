package com.amolven.nilaya.ui

import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.graphics.vector.group
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** One shape of an icon: a path in the 24 dp grid, stroked, filled, or both. */
class IconPart internal constructor(internal val d: String, internal val stroke: Boolean, internal val fill: Boolean)

private fun s(d: String) = IconPart(d, stroke = true, fill = false)
private fun f(d: String) = IconPart(d, stroke = false, fill = true)
private fun sf(d: String) = IconPart(d, stroke = true, fill = true)

/**
 * The app's icons: the HFCP mobile design's own drawings (the SVGs in mobile-design/icons, original, no third-party set),
 * 24 dp grid, 1.8 dp stroke, round caps and joins, with circles and rectangles written out as paths. [rotate] turns the
 * whole drawing about the centre (End is the phone handset turned 135°). Generated from the SVGs by
 * tools/icons2kt.py in the design scratchpad; add an icon there and here alike.
 */
enum class NIcons(internal val rotate: Float, internal vararg val parts: IconPart) {
    Attach(0f, s("M20 11.5l-8.2 8.2a5 5 0 0 1-7.1-7.1l8.5-8.5a3.3 3.3 0 0 1 4.7 4.7l-8.5 8.5a1.7 1.7 0 0 1-2.4-2.4l7.8-7.8")),
    Back(0f, s("M19 12H5"), s("M11 6l-6 6 6 6")),
    BellOff(0f, s("M8.2 6A6 6 0 0 1 18 11v4"), s("M6 11v5.5l-1.5 2h12"), s("M10 20.5a2 2 0 0 0 4 0"), s("M3 3l18 18")),
    Bell(0f, s("M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 2h-15z"), s("M10 20.5a2 2 0 0 0 4 0")),
    Block(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M6 6l12 12")),
    Bluetooth(0f, s("M7 7.5l10 9-5 4.5V3l5 4.5-10 9")),
    Camera(0f, s("M4 8.5h3l1.5-2h7l1.5 2h3v11H4z"), s("M8.8 13.5a3.2 3.2 0 1 0 6.4 0a3.2 3.2 0 1 0 -6.4 0Z")),
    Chat(0f, s("M20.5 11.5a8 8 0 0 1-11.7 7.1L4 20l1.4-4.4a8 8 0 1 1 15.1-4.1z")),
    CheckCircle(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M8 12.3l2.8 2.8L16.2 9.6")),
    Check(0f, s("M5 12.5l4.5 4.5L19 7.5")),
    Checks(0f, s("M2.5 12.5l4.5 4.5 9.5-9.5"), s("M12 16.5l.5.5 9.5-9.5")),
    ChevDown(0f, s("M6 9l6 6 6-6")),
    ChevRight(0f, s("M9 6l6 6-6 6")),
    ChevUp(0f, s("M6 15l6-6 6 6")),
    Close(0f, s("M6 6l12 12"), s("M18 6L6 18")),
    CloudOff(0f, s("M3 3l18 18"), s("M8.5 7.6A6 6 0 0 1 17.6 11a3.6 3.6 0 0 1 2.6 5.3"), s("M17 18.5H7a4.5 4.5 0 0 1-1.2-8.8")),
    Copy(0f, s("M10.5 8.5h7a2 2 0 0 1 2 2v7a2 2 0 0 1 -2 2h-7a2 2 0 0 1 -2 -2v-7a2 2 0 0 1 2 -2Z"), s("M15.5 8.5V6A1.5 1.5 0 0 0 14 4.5H6A1.5 1.5 0 0 0 4.5 6v8A1.5 1.5 0 0 0 6 15.5h2.5")),
    Devices(0f, s("M4 5h10a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1 -1.5 1.5h-10a1.5 1.5 0 0 1 -1.5 -1.5v-6a1.5 1.5 0 0 1 1.5 -1.5Z"), s("M1.5 17.5h11"), s("M18 8.5h2.5a1.5 1.5 0 0 1 1.5 1.5v8a1.5 1.5 0 0 1 -1.5 1.5h-2.5a1.5 1.5 0 0 1 -1.5 -1.5v-8a1.5 1.5 0 0 1 1.5 -1.5Z")),
    Download(0f, s("M12 4v11"), s("M7 10.5l5 5 5-5"), s("M5 19.5h14")),
    Edit(0f, s("M4 20h4L19 9l-4-4L4 16z"), s("M13.5 6.5l4 4")),
    End(135f, s("M6.5 3.5h3l1.5 4.5-2 1.5a11 11 0 0 0 5.5 5.5l1.5-2 4.5 1.5v3a2 2 0 0 1-2 2A16 16 0 0 1 4.5 5.5a2 2 0 0 1 2-2z")),
    Eye(0f, s("M2.5 12s3.5-6.5 9.5-6.5 9.5 6.5 9.5 6.5-3.5 6.5-9.5 6.5S2.5 12 2.5 12z"), s("M9.25 12a2.75 2.75 0 1 0 5.5 0a2.75 2.75 0 1 0 -5.5 0Z")),
    File(0f, s("M6 3.5h8l4.5 4.5v12.5H6z"), s("M14 3.5V8h4.5")),
    Flip(0f, s("M4 8.5h3l1.5-2h7l1.5 2h3v11H4z"), s("M9.2 13.2a2.9 2.9 0 0 1 5.2-1.2"), s("M14.8 14a2.9 2.9 0 0 1-5.2 1.2"), s("M14.6 10.4v1.8h-1.8"), s("M9.4 16.8V15h1.8")),
    Forward(0f, s("M14 6.5l5.5 5.5-5.5 5.5"), s("M19.5 12H10a5.5 5.5 0 0 0-5.5 5.5V19")),
    Globe(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M3.5 12h17"), s("M12 3.5c2.5 2.6 3.5 5.4 3.5 8.5s-1 5.9-3.5 8.5c-2.5-2.6-3.5-5.4-3.5-8.5s1-5.9 3.5-8.5z")),
    Grid(0f, s("M5.5 4h4a1.5 1.5 0 0 1 1.5 1.5v4a1.5 1.5 0 0 1 -1.5 1.5h-4a1.5 1.5 0 0 1 -1.5 -1.5v-4a1.5 1.5 0 0 1 1.5 -1.5Z"), s("M14.5 4h4a1.5 1.5 0 0 1 1.5 1.5v4a1.5 1.5 0 0 1 -1.5 1.5h-4a1.5 1.5 0 0 1 -1.5 -1.5v-4a1.5 1.5 0 0 1 1.5 -1.5Z"), s("M5.5 13h4a1.5 1.5 0 0 1 1.5 1.5v4a1.5 1.5 0 0 1 -1.5 1.5h-4a1.5 1.5 0 0 1 -1.5 -1.5v-4a1.5 1.5 0 0 1 1.5 -1.5Z"), s("M14.5 13h4a1.5 1.5 0 0 1 1.5 1.5v4a1.5 1.5 0 0 1 -1.5 1.5h-4a1.5 1.5 0 0 1 -1.5 -1.5v-4a1.5 1.5 0 0 1 1.5 -1.5Z")),
    Hand(0f, s("M8 13V6.5a1.5 1.5 0 0 1 3 0V12"), s("M11 11.5V5a1.5 1.5 0 0 1 3 0v6.5"), s("M14 11.5V6.5a1.5 1.5 0 0 1 3 0V14a7 7 0 0 1-7 7 6 6 0 0 1-5-3l-2-3.5a1.4 1.4 0 0 1 2.4-1.5L8 15")),
    History(0f, s("M4 12a8 8 0 1 0 2.3-5.6"), s("M4 4.5v4h4"), s("M12 8v4.5l3 2")),
    Image(0f, s("M5.5 5h13a2 2 0 0 1 2 2v10a2 2 0 0 1 -2 2h-13a2 2 0 0 1 -2 -2v-10a2 2 0 0 1 2 -2Z"), s("M7.4 10a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"), s("M4 17l5-5 4 4 2.5-2.5 4.5 4.5")),
    Info(0f, s("M3 12a9 9 0 1 0 18 0a9 9 0 1 0 -18 0Z"), s("M12 11v5.5"), f("M10.9 7.8a1.1 1.1 0 1 0 2.2 0a1.1 1.1 0 1 0 -2.2 0Z")),
    Key(0f, s("M4 15a4 4 0 1 0 8 0a4 4 0 1 0 -8 0Z"), s("M11 12l8.5-8.5"), s("M16.5 6.5l2.5 2.5"), s("M14 9l2 2")),
    Link(0f, s("M10 14a3.5 3.5 0 0 0 5 0l3.5-3.5a3.5 3.5 0 0 0-5-5L12 7"), s("M14 10a3.5 3.5 0 0 0-5 0L5.5 13.5a3.5 3.5 0 0 0 5 5L12 17")),
    LkCompromised(0f, s("M7.5 10.5h9a2.5 2.5 0 0 1 2.5 2.5v5a2.5 2.5 0 0 1 -2.5 2.5h-9a2.5 2.5 0 0 1 -2.5 -2.5v-5a2.5 2.5 0 0 1 2.5 -2.5Z"), s("M8 10.5V7.5a4 4 0 0 1 7.7-1.6"), s("M10 13.5l4 4"), s("M14 13.5l-4 4")),
    Home(0f, s("M4 10.5L12 4l8 6.5V19a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 19z"), s("M9.75 20.5v-5.5h4.5v5.5")),
    LkLocal(0f, s("M4 10.5L12 4l8 6.5V19a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 19z"), s("M10.2 13a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0 -3.6 0Z"), s("M12 14.8v2.7")),
    LkMiddleman(0f, s("M2.5 12s3.5-6.5 9.5-6.5 9.5 6.5 9.5 6.5-3.5 6.5-9.5 6.5S2.5 12 2.5 12z"), sf("M9 12a3 3 0 1 0 6 0a3 3 0 1 0 -6 0Z")),
    LkPlatform(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M3.5 12h17"), s("M12 3.5c2.5 2.6 3.5 5.4 3.5 8.5s-1 5.9-3.5 8.5c-2.5-2.6-3.5-5.4-3.5-8.5s1-5.9 3.5-8.5z")),
    LkSecure(0f, s("M7.5 10.5h9a2.5 2.5 0 0 1 2.5 2.5v5a2.5 2.5 0 0 1 -2.5 2.5h-9a2.5 2.5 0 0 1 -2.5 -2.5v-5a2.5 2.5 0 0 1 2.5 -2.5Z"), s("M8 10.5V7.5a4 4 0 0 1 8 0v3"), s("M12 14.5v2.5")),
    Logout(0f, s("M14 4.5h4.5A1.5 1.5 0 0 1 20 6v12a1.5 1.5 0 0 1-1.5 1.5H14"), s("M10 8l-4 4 4 4"), s("M6 12h9")),
    MicOff(0f, s("M15 10.5V6a3 3 0 0 0-5.8-1"), s("M9 9v2a3 3 0 0 0 4.6 2.5"), s("M18.5 11a6.5 6.5 0 0 1-1 3.4M5.5 11a6.5 6.5 0 0 0 10.2 5.3"), s("M12 17.5V21"), s("M3 3l18 18")),
    Mic(0f, s("M12 3h0a3 3 0 0 1 3 3v5a3 3 0 0 1 -3 3h0a3 3 0 0 1 -3 -3v-5a3 3 0 0 1 3 -3Z"), s("M5.5 11a6.5 6.5 0 0 0 13 0"), s("M12 17.5V21")),
    More(0f, f("M10.4 5a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"), f("M10.4 12a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"), f("M10.4 19a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z")),
    NewChat(0f, s("M20.5 11.5a8 8 0 0 1-11.7 7.1L4 20l1.4-4.4a8 8 0 1 1 15.1-4.1z"), s("M12.5 8v7"), s("M9 11.5h7")),
    Palette(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), sf("M12 3.5a8.5 8.5 0 0 1 0 17z")),
    People(0f, s("M5.75 8.5a3.25 3.25 0 1 0 6.5 0a3.25 3.25 0 1 0 -6.5 0Z"), s("M2.5 19.5a6.5 6.5 0 0 1 13 0"), s("M15.5 5.5a3.2 3.2 0 0 1 0 6.2"), s("M17.5 13.6a6.5 6.5 0 0 1 4 5.9")),
    PersonAdd(0f, s("M6.25 8a3.75 3.75 0 1 0 7.5 0a3.75 3.75 0 1 0 -7.5 0Z"), s("M2.5 20a7.5 7.5 0 0 1 15 0"), s("M19 7.5v6"), s("M16 10.5h6")),
    Person(0f, s("M8.25 8a3.75 3.75 0 1 0 7.5 0a3.75 3.75 0 1 0 -7.5 0Z"), s("M4.5 20a7.5 7.5 0 0 1 15 0")),
    Phone(0f, s("M6.5 3.5h3l1.5 4.5-2 1.5a11 11 0 0 0 5.5 5.5l1.5-2 4.5 1.5v3a2 2 0 0 1-2 2A16 16 0 0 1 4.5 5.5a2 2 0 0 1 2-2z")),
    Photo(0f, s("M5.5 5h13a2 2 0 0 1 2 2v10a2 2 0 0 1 -2 2h-13a2 2 0 0 1 -2 -2v-10a2 2 0 0 1 2 -2Z"), s("M7.4 10a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"), s("M4 17l5-5 4 4 2.5-2.5 4.5 4.5")),
    Pin(0f, s("M12 21s-6.5-5.7-6.5-11a6.5 6.5 0 0 1 13 0c0 5.3-6.5 11-6.5 11z"), s("M9.7 10a2.3 2.3 0 1 0 4.6 0a2.3 2.3 0 1 0 -4.6 0Z")),
    Plus(0f, s("M12 5v14"), s("M5 12h14")),
    Qr(0f, s("M5 4h4a1 1 0 0 1 1 1v4a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1v-4a1 1 0 0 1 1 -1Z"), s("M15 4h4a1 1 0 0 1 1 1v4a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1v-4a1 1 0 0 1 1 -1Z"), s("M5 14h4a1 1 0 0 1 1 1v4a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1v-4a1 1 0 0 1 1 -1Z"), s("M14 14h2.5v2.5H14z"), s("M17.5 17.5H20V20h-2.5z"), s("M14 19.5h1"), s("M19.5 14v1")),
    Refresh(0f, s("M19.5 12a7.5 7.5 0 1 1-2.2-5.3"), s("M19.5 4.5v4h-4")),
    Reply(0f, s("M10 6.5L4.5 12l5.5 5.5"), s("M4.5 12H14a5.5 5.5 0 0 1 5.5 5.5V19")),
    Search(0f, s("M4.5 11a6.5 6.5 0 1 0 13 0a6.5 6.5 0 1 0 -13 0Z"), s("M16 16l4.5 4.5")),
    Send(0f, s("M12 19V5"), s("M6 11l6-6 6 6")),
    Server(0f, s("M6 4h12a2 2 0 0 1 2 2v3a2 2 0 0 1 -2 2h-12a2 2 0 0 1 -2 -2v-3a2 2 0 0 1 2 -2Z"), s("M6 13h12a2 2 0 0 1 2 2v3a2 2 0 0 1 -2 2h-12a2 2 0 0 1 -2 -2v-3a2 2 0 0 1 2 -2Z"), f("M6.5 7.5a1 1 0 1 0 2 0a1 1 0 1 0 -2 0Z"), f("M6.5 16.5a1 1 0 1 0 2 0a1 1 0 1 0 -2 0Z")),
    Share(0f, s("M15.75 5.5a2.25 2.25 0 1 0 4.5 0a2.25 2.25 0 1 0 -4.5 0Z"), s("M3.75 12a2.25 2.25 0 1 0 4.5 0a2.25 2.25 0 1 0 -4.5 0Z"), s("M15.75 18.5a2.25 2.25 0 1 0 4.5 0a2.25 2.25 0 1 0 -4.5 0Z"), s("M8 11l8-4.3"), s("M8 13l8 4.3")),
    Shield(0f, s("M12 3.5l7 3v5.5c0 4.5-3 7.6-7 9-4-1.4-7-4.5-7-9V6.5z")),
    Sliders(0f, s("M4 7h9"), s("M19 7h1"), s("M13.5 7a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0 -5 0Z"), s("M4 17h3"), s("M13 17h7"), s("M7.5 17a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0 -5 0Z")),
    Smile(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M8.5 14a4.5 4.5 0 0 0 7 0"), f("M8 10a1 1 0 1 0 2 0a1 1 0 1 0 -2 0Z"), f("M14 10a1 1 0 1 0 2 0a1 1 0 1 0 -2 0Z")),
    Speaker(0f, s("M4 9.5h3.5L12 5.5v13l-4.5-4H4z"), s("M15.5 9a4 4 0 0 1 0 6"), s("M18 6.5a7.5 7.5 0 0 1 0 11")),
    Textsize(0f, s("M3 18l4.5-12L12 18"), s("M4.7 14h5.6"), s("M14 18l3.25-8.5L20.5 18"), s("M15.2 15.2h4.1")),
    Ticket(0f, s("M3.5 7.5A1.5 1.5 0 0 1 5 6h14a1.5 1.5 0 0 1 1.5 1.5V10a2 2 0 0 0 0 4v2.5A1.5 1.5 0 0 1 19 18H5a1.5 1.5 0 0 1-1.5-1.5V14a2 2 0 0 0 0-4z"), s("M14 6.5v2M14 10.5v2M14 14.5v2")),
    Timer(0f, s("M4.5 13.5a7.5 7.5 0 1 0 15 0a7.5 7.5 0 1 0 -15 0Z"), s("M12 13.5V9.5"), s("M9.5 2.5h5"), s("M18.5 6.5l1.5-1.5")),
    Trash(0f, s("M4.5 7h15"), s("M9.5 7V4.5h5V7"), s("M6.5 7l1 13h9l1-13")),
    VideoOff(0f, s("M9 6.5h4a2.5 2.5 0 0 1 2.5 2.5v3"), s("M15.5 10.5l5-3v9l-3.5-2.1"), s("M15.5 15.5V15a2.5 2.5 0 0 1-2.5 2.5H5A2.5 2.5 0 0 1 2.5 15V9A2.5 2.5 0 0 1 4.5 6.6"), s("M3 3l18 18")),
    Video(0f, s("M5 6.5h8a2.5 2.5 0 0 1 2.5 2.5v6a2.5 2.5 0 0 1 -2.5 2.5h-8a2.5 2.5 0 0 1 -2.5 -2.5v-6a2.5 2.5 0 0 1 2.5 -2.5Z"), s("M15.5 10.5l5-3v9l-5-3z")),
    // Not in the design's set; drawn in the same style.
    Alert(0f, s("M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z"), s("M12 7.5v5M12 16v.5")),
    Clock(0f, s("M3.5 12a8.5 8.5 0 1 0 17 0a8.5 8.5 0 1 0 -17 0Z"), s("M12 7v5l3.2 2")),
    Checklist(0f, s("M4 6.5l1.5 1.5L8 5.2"), s("M4 13l1.5 1.5L8 11.7"), s("M5 18.8h2"), s("M11 6.8h9"), s("M11 13.2h9"), s("M11 18.8h9")),
    Poll(0f, s("M4 5h10v3.4H4z"), s("M4 10.3h16v3.4H4z"), s("M4 15.6h7V19H4z")),
    Pushpin(0f, s("M9 4h6l-.7 6 3.2 3.5H6.5L9.7 10z"), s("M12 13.5V20.5")),
    Bot(0f, s("M5 9h14v10H5z"), s("M12 5v4M9 13.5h.01M15 13.5h.01M9.5 16.5h5")),
    Cloud(0f, s("M7 18.5a4.5 4.5 0 0 1-.6-8.96A6 6 0 0 1 18 10.5a4 4 0 0 1-.5 8H7Z")),
    Headphones(0f, s("M4 15v-3a8 8 0 0 1 16 0v3"), s("M4 15h3v5H5.5A1.5 1.5 0 0 1 4 18.5zM20 15h-3v5h1.5a1.5 1.5 0 0 0 1.5-1.5z")),
    Keypad(0f, f("M5.4 5a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM10.4 5a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM15.4 5a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"),
        f("M5.4 10a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM10.4 10a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM15.4 10a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z"),
        f("M5.4 15a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM10.4 15a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM15.4 15a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0ZM10.4 20a1.6 1.6 0 1 0 3.2 0a1.6 1.6 0 1 0 -3.2 0Z")),
    Play(0f, sf("M8 5.5v13l10.5-6.5z")),
    Pause(0f, sf("M7.5 5.5h2.5v13H7.5z"), sf("M14 5.5h2.5v13H14z")),
    Transfer(0f, s("M5.5 5h2.6l1.3 3.8-1.7 1.3a9.5 9.5 0 0 0 4.8 4.8l1.3-1.7 3.8 1.3v2.6a1.8 1.8 0 0 1-1.8 1.8A13.8 13.8 0 0 1 3.7 6.8 1.8 1.8 0 0 1 5.5 5z"), s("M14 6h7"), s("M18 3l3 3-3 3")),
    Voicemail(0f, s("M2.5 12a4 4 0 1 0 8 0a4 4 0 1 0 -8 0Z"), s("M13.5 12a4 4 0 1 0 8 0a4 4 0 1 0 -8 0Z"), s("M6.5 16h11")),
    PhoneMissed(0f, s("M6.5 3.5h3l1.5 4.5-2 1.5a11 11 0 0 0 5.5 5.5l1.5-2 4.5 1.5v3a2 2 0 0 1-2 2A16 16 0 0 1 4.5 5.5a2 2 0 0 1 2-2z"), s("M15 3l6 6M21 3l-6 6")),
    Tunnel(0f, s("M3.5 20v-7.5a8.5 8.5 0 0 1 17 0V20"), s("M8 20v-7a4 4 0 0 1 8 0v7"), s("M2.5 20h19")),
    Wired(0f, s("M8 3.5v5M12 3.5v5"), s("M6 8.5h8v3a4 4 0 0 1-8 0z"), s("M10 15.5v2a3 3 0 0 0 3 3h5.5")),

    // Network glyphs for the chat marks (the network badge on avatars and the send button). Plain shapes drawn here,
    // never a network's logo: XMPP two linked nodes (the marks board's glyph), Matrix square brackets, a bridge for
    // bridged platforms (WhatsApp, Signal, Discord…), and three dots for any other network.
    NetXmpp(0f, s("M2 12a3.4 3.4 0 1 0 6.8 0a3.4 3.4 0 1 0 -6.8 0Z"), s("M15.2 12a3.4 3.4 0 1 0 6.8 0a3.4 3.4 0 1 0 -6.8 0Z"), s("M8.8 12h6.4")),
    NetMatrix(0f, s("M8.5 4.5h-4v15h4"), s("M15.5 4.5h4v15h-4")),
    NetBridge(0f, s("M2.5 17h19"), s("M4.5 17v-2.5a7.5 7.5 0 0 1 15 0V17"), s("M9 17v-3.5M15 17v-3.5M12 17v-4.5")),
    NetOther(0f, f("M4 12a2 2 0 1 0 4 0a2 2 0 1 0 -4 0Z"), f("M10 12a2 2 0 1 0 4 0a2 2 0 1 0 -4 0Z"), f("M16 12a2 2 0 1 0 4 0a2 2 0 1 0 -4 0Z")),
    ;
}

private val vectors = HashMap<Triple<NIcons, Boolean, Float>, ImageVector>()

private fun NIcons.vector(filled: Boolean, stroke: Float): ImageVector = vectors.getOrPut(Triple(this, filled, stroke)) {
    ImageVector.Builder(name = name, defaultWidth = 24.dp, defaultHeight = 24.dp, viewportWidth = 24f, viewportHeight = 24f).apply {
        group(rotate = rotate, pivotX = 12f, pivotY = 12f) {
            parts.forEach { p ->
                val fill = filled || p.fill
                val strokeIt = if (filled) false else p.stroke
                addPath(
                    pathData = addPathNodes(p.d),
                    fill = if (fill) SolidColor(Color.Black) else null,
                    stroke = if (strokeIt) SolidColor(Color.Black) else null,
                    strokeLineWidth = stroke,
                    strokeLineCap = StrokeCap.Round,
                    strokeLineJoin = StrokeJoin.Round,
                )
            }
        }
    }.build()
}

/**
 * One icon. Give a [description] when the icon is the only label for something. [stroke] is the line width in the
 * 24 dp grid: 1.8 normally, 2 to 2.2 inside filled circles and pills (the design's lock icons, send, call controls).
 * [filled] fills every shape instead of outlining it.
 */
@Composable
fun NIcon(
    icon: NIcons,
    modifier: Modifier = Modifier,
    tint: Color = Nilaya.colors.fg,
    size: Dp = 24.dp,
    description: String? = null,
    filled: Boolean = false,
    stroke: Float = 1.8f,
) {
    Image(
        painter = rememberVectorPainter(icon.vector(filled, stroke)),
        contentDescription = description,
        modifier = modifier.size(size),
        colorFilter = ColorFilter.tint(tint),
    )
}
