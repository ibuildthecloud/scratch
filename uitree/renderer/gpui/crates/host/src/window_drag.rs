//! `window-drag=on` (core.md § Node files): the node is a handle that
//! moves its window, as a title bar is, for windows with `titlebar=custom`
//! or `none`. It changes nothing about how the node looks.
//!
//! - Press and move: the window moves (`start_window_move`, which hands
//!   the drag to the window manager). The move starts on the first motion,
//!   not the press, so a click and a double-click still arrive.
//! - Double-click: maximizes or restores (macOS: the user's title bar
//!   double-click action).
//! - Windows: the area is also the native caption (`WindowControlArea::Drag`),
//!   so Windows' own move, snap and title bar menu apply.
//!
//! A press a child took (a button, an input: anything that prevents the
//! default) doesn't move the window.

use std::cell::Cell;

use gpui::{InteractiveElement, MouseButton, WindowControlArea};

thread_local! {
    /// A press on a handle that may yet become a move. One pointer, so one
    /// flag for every handle.
    static ARMED: Cell<bool> = const { Cell::new(false) };
}

pub(crate) fn apply(el: gpui::Stateful<gpui::Div>) -> gpui::Stateful<gpui::Div> {
    #[cfg(target_family = "wasm")]
    return el;
    #[cfg(not(target_family = "wasm"))]
    el.window_control_area(WindowControlArea::Drag)
        .on_mouse_down(MouseButton::Left, |ev, window, _| {
            if ev.click_count == 2 && !window.default_prevented() {
                ARMED.set(false);
                #[cfg(target_os = "macos")]
                window.titlebar_double_click();
                #[cfg(not(target_os = "macos"))]
                window.zoom_window();
                return;
            }
            ARMED.set(!window.default_prevented());
        })
        .on_mouse_up(MouseButton::Left, |_, _, _| ARMED.set(false))
        .on_mouse_down_out(|_, _, _| ARMED.set(false))
        .on_mouse_move(|ev, window, cx| {
            if ev.pressed_button != Some(MouseButton::Left) {
                ARMED.set(false);
                return;
            }
            if ARMED.replace(false) {
                cx.stop_active_drag(window);
                window.start_window_move();
            }
        })
}
