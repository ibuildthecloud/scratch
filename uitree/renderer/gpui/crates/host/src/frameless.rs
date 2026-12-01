//! `titlebar=none` or `custom` on X11 without a compositor (WSLg's XWayland, a bare
//! X server): GPUI asks for client-side decorations only when a
//! compositor that understands `_GTK_FRAME_EXTENTS` is running, and
//! otherwise falls back to the window manager's frame. The window then
//! has a titlebar after all.
//!
//! A window manager reads `_MOTIF_WM_HINTS` when the window is mapped, not
//! when it changes, so the window is unmapped, given "no decorations" and
//! mapped again. Everywhere else (macOS, Windows, Wayland, X11 with a
//! compositor) GPUI's own `titlebar: None` already does it.

use gpui::Window;

/// Takes the window manager's frame off an open window if GPUI left it on.
pub(crate) fn ensure(window: &mut Window) {
    #[cfg(any(target_os = "linux", target_os = "freebsd"))]
    {
        use raw_window_handle::{HasDisplayHandle as _, HasWindowHandle as _, RawDisplayHandle, RawWindowHandle};
        // GPUI honoured the request: nothing to do.
        if !matches!(window.window_decorations(), gpui::Decorations::Server) {
            return;
        }
        let Ok(handle) = window.window_handle() else { return };
        let RawWindowHandle::Xcb(h) = handle.as_raw() else { return };
        if let Ok(d) = window.display_handle()
            && let RawDisplayHandle::Xcb(d) = d.as_raw()
            && let Some(conn) = d.connection
        {
            x11(conn.as_ptr(), h.window.get());
        }
    }
    #[cfg(not(any(target_os = "linux", target_os = "freebsd")))]
    let _ = window;
}

#[cfg(any(target_os = "linux", target_os = "freebsd"))]
fn x11(conn: *mut std::ffi::c_void, window: u32) {
    use x11rb::connection::Connection as _;
    use x11rb::protocol::xproto::{ConnectionExt as _, PropMode};
    use x11rb::wrapper::ConnectionExt as _;
    use x11rb::xcb_ffi::XCBConnection;
    // SAFETY: GPUI's own xcb connection, borrowed: `false` leaves it open.
    let Ok(c) = (unsafe { XCBConnection::from_raw_xcb_connection(conn, false) }) else { return };
    let Ok(Ok(atom)) = c.intern_atom(false, b"_MOTIF_WM_HINTS").map(|r| r.reply()) else { return };
    let atom = atom.atom;
    // flags = MWM_HINTS_DECORATIONS, decorations = 0.
    let hints: [u32; 5] = [1 << 1, 0, 0, 0, 0];
    let ok = c.unmap_window(window).is_ok()
        && c.change_property32(PropMode::REPLACE, window, atom, atom, &hints).is_ok()
        && c.map_window(window).is_ok();
    if ok {
        let _ = c.flush();
    }
}
