//! The C ABI, include/uitcore.h. Owner: the spike (W0) writes and freezes
//! it; after the freeze a change needs a bump of UIT_ABI_VERSION and a note
//! to every renderer workstream.
//!
//! Rules (ARCHITECTURE.md § The ABI): one owner thread; the core wakes, the
//! renderer pumps; borrowed reads valid until the next uit_pump; no
//! callbacks into the renderer during a pump except wake; errors are
//! negative codes plus uit_last_error; panics abort, nothing unwinds.
//!
//! Version 1, backed by the tree (W3): the owner thread owns the `Tree`;
//! 9P threads reach it through ninep/ns.zig's `TreeFs`, the `OpQueue` and
//! published snapshots. Reads here come from the state the last pump
//! pinned, so input calls between pumps (which change the tree at once)
//! never invalidate what the renderer borrowed.

const std = @import("std");
const builtin = @import("builtin");
const treem = @import("tree/root.zig");
const types = @import("types/root.zig");
const proto = @import("proto/root.zig");
const machine = @import("machine/root.zig");
const machine_web = @import("machine/web.zig");
const ninep = @import("ninep/root.zig");
const web = @import("web.zig");
const render = @import("render/root.zig");

const Io = std.Io;
const Allocator = std.mem.Allocator;

/// Must match UIT_ABI_VERSION in include/uitcore.h.
pub const abi_version: u32 = 9;

// ---------------------------------------------------------------------
// The header's types. Keep in step with include/uitcore.h; the test at
// the bottom checks the constants, renderer/gpui's sizes test the layout.

pub const UitNode = u32;

pub const UitStr = extern struct {
    ptr: ?[*]const u8 = null,
    len: usize = 0,

    pub fn of(s: []const u8) UitStr {
        return .{ .ptr = if (s.len == 0) null else s.ptr, .len = s.len };
    }
    pub fn lit(comptime s: []const u8) UitStr {
        return .{ .ptr = s.ptr, .len = s.len };
    }
    pub fn slice(s: UitStr) []const u8 {
        return if (s.ptr) |p| p[0..s.len] else "";
    }
};

pub const UitAttr = extern struct { name: UitStr = .{}, value: UitStr = .{} };

pub const UitConn = ninep.transport.UitConn;

pub const UIT_OK: c_int = 0;
pub const UIT_EINVAL: c_int = -1;
pub const UIT_ENOMEM: c_int = -2;
pub const UIT_ENOTFOUND: c_int = -3;
pub const UIT_EINUSE: c_int = -4;
pub const UIT_EBADVALUE: c_int = -5;
pub const UIT_ETHREAD: c_int = -6;
pub const UIT_ENOTSUP: c_int = -7;
pub const UIT_EGONE: c_int = -8;
pub const UIT_EVERSION: c_int = -9;
pub const UIT_EIO: c_int = -10;
pub const UIT_ETYPES: c_int = -11;

pub const UitConfig = extern struct {
    abi_version: u32,
    types: UitStr,
    style_words: UitStr,
    theme_tokens: UitStr,
    system_dark: u32,
    wake: ?*const fn (?*anyopaque) callconv(.c) void,
    wake_ctx: ?*anyopaque,
};

pub const UitMachineArgs = extern struct {
    prog: UitStr,
    argv: ?[*]const UitStr,
    argc: usize,
    root: UitStr,
    cwd: UitStr,
    dirs: ?[*]const UitStr,
    n_dirs: usize,
    env: ?[*]const UitStr,
    n_env: usize,
    h9_flags: ?[*]const UitStr,
    n_h9_flags: usize,
    out_fd: c_int,
    err_fd: c_int,
};

pub const UitPropChange = extern struct { node: UitNode, file: UitStr };

pub const UIT_CMD_WINDOW: u32 = 1;
pub const UIT_CMD_WINDOW_CTL: u32 = 2;
pub const UIT_CMD_QUIT: u32 = 3;
pub const UIT_CMD_MENUS: u32 = 4;
pub const UIT_CMD_KEYMAP: u32 = 5;
pub const UIT_CMD_THEME: u32 = 6;
pub const UIT_CMD_SET_ACTION: u32 = 7;
pub const UIT_CMD_OVERLAY: u32 = 8;
pub const UIT_CMD_FOCUS: u32 = 9;
pub const UIT_CMD_CLIPBOARD: u32 = 10;
pub const UIT_CMD_COMPONENT_VERB: u32 = 11;
pub const UIT_CMD_ANSWER: u32 = 12;
pub const UIT_CMD_REDRAW: u32 = 13;
pub const UIT_CMD_THEME_LOAD: u32 = 14;
pub const UIT_CMD_ASSETS: u32 = 15;
pub const UIT_CMD_APP_CTL: u32 = 16;

pub const UitCtl = extern struct {
    verb: UitStr = .{},
    args: ?[*]const UitStr = null,
    n_args: usize = 0,
    attrs: ?[*]const UitAttr = null,
    n_attrs: usize = 0,
};

pub const UitHostCmd = extern struct {
    tag: u32,
    win: UitStr = .{},
    node: UitNode = 0,
    name: UitStr = .{},
    ctl: UitCtl = .{},
    seq: u64 = 0,
    flag: i32 = 0,
    flag2: i32 = 0,
    answer: UitStr = .{},
};

pub const UitChanges = extern struct {
    dirty_windows: ?[*]const UitStr = null,
    n_dirty: usize = 0,
    created: ?[*]const UitNode = null,
    n_created: usize = 0,
    removed: ?[*]const UitNode = null,
    n_removed: usize = 0,
    props: ?[*]const UitPropChange = null,
    n_props: usize = 0,
    cmds: ?[*]const UitHostCmd = null,
    n_cmds: usize = 0,
    exited: i32 = 0,
    exit_status: UitStr = .{},
    /// ABI 7: files a renderer changed through uit_mirror. Not in
    /// `props`; a host with one renderer can ignore them.
    mirrors: ?[*]const UitPropChange = null,
    n_mirrors: usize = 0,
    /// ABI 9: terminal nodes whose rows, cursor, styles or size changed.
    /// Empty until the terminal node is wired into the tree (T3).
    terms: ?[*]const UitTermChange = null,
    n_terms: usize = 0,
};

// ---- Terminal nodes (ABI 9). The contracts (T1) freeze these; the
// calls answer UIT_ENOTSUP until the tree glue (T3) fills them in.

pub const UIT_TERM_ROWS: u32 = 1;
pub const UIT_TERM_ALL: u32 = 2;
pub const UIT_TERM_CURSOR: u32 = 4;
pub const UIT_TERM_STYLES: u32 = 8;
pub const UIT_TERM_STYLES_RESET: u32 = 16;
pub const UIT_TERM_SIZE: u32 = 32;

pub const UitTermChange = extern struct {
    node: UitNode = 0,
    what: u32 = 0,
    rows: ?[*]const u32 = null,
    n_rows: usize = 0,
};

/// UitTermStyle.flags: the same bits, in the same order, as
/// term.engine.Flags, so a style converts with a bitcast.
pub const UIT_TERM_BOLD: u32 = 1;
pub const UIT_TERM_FAINT: u32 = 2;
pub const UIT_TERM_ITALIC: u32 = 4;
pub const UIT_TERM_INVERSE: u32 = 8;
pub const UIT_TERM_STRIKE: u32 = 16;
pub const UIT_TERM_BLINK: u32 = 32;
pub const UIT_TERM_INVISIBLE: u32 = 64;
pub const UIT_TERM_OVERLINE: u32 = 128;

pub const UitTermStyle = extern struct {
    fg: u32 = 0,
    bg: u32 = 0,
    underline_color: u32 = 0,
    flags: u32 = 0,
    underline: u32 = 0,
};

pub const UitTermRun = extern struct {
    col: u32 = 0,
    width: u32 = 0,
    style: u32 = 0,
    selected: u32 = 0,
    text: UitStr = .{},
};

pub const UitTermRow = extern struct {
    y: u32 = 0,
    runs: ?[*]const UitTermRun = null,
    n_runs: usize = 0,
};

pub const UitTermCursor = extern struct {
    x: u32 = 0,
    y: u32 = 0,
    shape: u32 = 0,
    visible: i32 = 0,
    blink: i32 = 0,
    cols: u32 = 0,
    rows: u32 = 0,
};

pub const UIT_TERM_PRESS: u32 = 0;
pub const UIT_TERM_RELEASE: u32 = 1;
pub const UIT_TERM_MOVE: u32 = 2;
pub const UIT_TERM_BUTTON_NONE: u32 = 0;
pub const UIT_TERM_BUTTON_LEFT: u32 = 1;
pub const UIT_TERM_BUTTON_MIDDLE: u32 = 2;
pub const UIT_TERM_BUTTON_RIGHT: u32 = 3;
pub const UIT_TERM_MOD_SHIFT: u32 = 1;
pub const UIT_TERM_MOD_ALT: u32 = 2;
pub const UIT_TERM_MOD_CTRL: u32 = 4;
pub const UIT_TERM_MOD_SUPER: u32 = 8;

pub const UitTermMouse = extern struct {
    action: u32 = 0,
    button: u32 = 0,
    col: u32 = 0,
    row: u32 = 0,
    mods: u32 = 0,
    clicks: u32 = 1,
};

pub const UIT_ARG_NONE: u32 = 0;
pub const UIT_ARG_PX: u32 = 1;
pub const UIT_ARG_PERCENT: u32 = 2;
pub const UIT_ARG_REM: u32 = 3;
pub const UIT_ARG_NUMBER: u32 = 4;
pub const UIT_ARG_RGBA: u32 = 5;
pub const UIT_ARG_TEXT: u32 = 6;

pub const UitStyleArg = extern struct {
    kind: u32 = UIT_ARG_NONE,
    a: f32 = 0,
    rgba: u32 = 0,
    text: UitStr = .{},
};

pub const UIT_STATE_BASE: u32 = 0;
pub const UIT_STATE_HOVER: u32 = 1;
pub const UIT_STATE_ACTIVE: u32 = 2;
pub const UIT_STATE_FOCUS: u32 = 3;
pub const UIT_STATE_DISABLED: u32 = 4;
pub const UIT_STATE_DROP_OVER: u32 = 5;
pub const UIT_STATE_GROUP_HOVER: u32 = 6;

pub const UitStyleWord = extern struct {
    name: UitStr = .{},
    state: u32 = UIT_STATE_BASE,
    group: UitStr = .{},
    args: ?[*]const UitStyleArg = null,
    n_args: usize = 0,
};

pub const UitLine = extern struct { fields: ?[*]const UitStr, n_fields: usize, indent: u32 };
pub const UitLines = extern struct { lines: ?[*]const UitLine, n: usize };

pub const UitKeyBinding = extern struct { keystroke: UitStr, action: UitStr, context: UitStr, global: u32 };

pub const UitMenuItem = extern struct {
    kind: u32,
    depth: u32,
    id: UitStr,
    label: UitStr,
    key: UitStr,
    icon: UitStr,
    role: UitStr,
    menu: UitStr,
    enabled: i32,
    check: i32,
};

pub const UitDragMsg = extern struct {
    kind: u32,
    drag: u64,
    node: UitNode,
    x: f32,
    y: f32,
    attrs: ?[*]const UitAttr,
    n_attrs: usize,
};

// ---------------------------------------------------------------------
// ---------------------------------------------------------------------
// The core

pub const Core = struct {
    gpa: Allocator,
    threaded: Io.Threaded,
    owner: std.Thread.Id,
    cat: types.Catalog,
    tree: *treem.Tree,
    queue: treem.OpQueue,
    tfs: ninep.ns.TreeFs = undefined,
    wake_fn: ?*const fn (?*anyopaque) callconv(.c) void,
    wake_ctx: ?*anyopaque,
    /// Set from any thread by uit_shutdown; the next pump tells the tree.
    gone: std.atomic.Value(bool) = .init(false),
    err_buf: [512]u8 = undefined,
    err_len: usize = 0,
    /// The 9P server, listeners and mounts (W4), made on first use.
    host: ?*ninep.host.Host = null,
    /// The app's machine: h9 on a thread, or the page's in the browser.
    runner: ?*Runner = null,
    /// The machine's exit, from its thread, under `exit_mu`.
    exit_mu: Io.Mutex = .init,
    exited: bool = false,
    exit_status: ?[]u8 = null,
    /// Borrowed results of reads, freed at the next pump.
    reads: std.heap.ArenaAllocator,
    /// The state reads come from: what the renderer draws, pinned at the
    /// last pump.
    pinned: ?*treem.state.State = null,
    styles: std.AutoHashMapUnmanaged(treem.Handle, []const UitStyleWord) = .empty,
    /// Wakes the renderer while a batch or a request has a deadline.
    timer: ?web.Thread = null,
    timers_due: std.atomic.Value(bool) = .init(false),
    stopping: std.atomic.Value(bool) = .init(false),
    /// The renderer tree (protocols/render.md), made by the first
    /// uit_render_* call.
    render: ?*render.hub.Hub = null,
    /// uit_render_dial: this core draws a remote app; its tree is that
    /// app's, from the stream, and input goes back over 9P.
    remote: ?*render.dial.Remote = null,

    pub fn io(c: *Core) Io {
        if (web.enabled) return web.io();
        return c.threaded.io();
    }

    pub fn wake(c: *Core) void {
        if (c.wake_fn) |f| f(c.wake_ctx);
    }

    fn wakeQueue(ctx: ?*anyopaque) void {
        const c: *Core = @ptrCast(@alignCast(ctx.?));
        c.wake();
    }

    /// The core's 9P host, serving the tree. A host (uitree-headless)
    /// mounts its own directories on it before anything connects.
    pub fn getHost(c: *Core) !*ninep.host.Host {
        if (c.host) |h| return h;
        c.tfs = .{ .gpa = c.gpa, .t = c.tree, .q = &c.queue };
        c.host = try ninep.host.Host.create(c.gpa, c.io(), c.tfs.fs());
        return c.host.?;
    }

    /// Moves the tree's clock forward (`/debug/inject tick`); runs what
    /// falls due. Owner thread.
    pub fn advanceClock(c: *Core, ns: u64) void {
        c.tree.advanceClock(ns) catch {};
        c.wake();
    }

    fn setText(c: *Core, s: []const u8) void {
        const n = @min(s.len, c.err_buf.len);
        @memcpy(c.err_buf[0..n], s[0..n]);
        c.err_len = n;
    }

    /// A tree error as a UitErr, with its text for uit_last_error.
    fn fail(c: *Core, e: anyerror) c_int {
        if (e == error.OutOfMemory) {
            c.setText("out of memory");
            return UIT_ENOMEM;
        }
        const code = proto.Code.fromError(e) orelse {
            c.setText(@errorName(e));
            return UIT_EINVAL;
        };
        const last = c.tree.lastError();
        c.setText(if (last.len > 0) last else code.phrase());
        return switch (code) {
            .not_found, .gone => UIT_ENOTFOUND,
            .in_use => UIT_EINUSE,
            .app_gone => UIT_EGONE,
            .unsupported => UIT_ENOTSUP,
            else => UIT_EBADVALUE,
        };
    }

    fn checkOwner(c: *Core) bool {
        if (builtin.mode == .Debug) std.debug.assert(std.Thread.getCurrentId() == c.owner);
        return std.Thread.getCurrentId() == c.owner;
    }

    fn st(c: *Core) *const treem.state.State {
        return c.pinned orelse c.tree.committed();
    }

    /// The state the last pump pinned. Owner thread. The renderer tree
    /// (render/) encodes from it at the end of a pump.
    pub fn state(c: *Core) *const treem.state.State {
        return c.st();
    }

    fn node(c: *Core, h: UitNode) ?*const treem.state.Node {
        return c.st().node(h);
    }

    fn timerLoop(c: *Core) void {
        while (!c.stopping.load(.acquire)) {
            c.io().sleep(.fromMilliseconds(100), .awake) catch {};
            if (c.timers_due.load(.acquire) and !c.stopping.load(.acquire)) c.wake();
        }
    }
};

fn monoNow(c: *Core) u64 {
    const ns = Io.Clock.awake.now(c.io()).nanoseconds;
    return if (ns < 0) 0 else @intCast(ns);
}

const gpa_default = std.heap.c_allocator;

// ---------------------------------------------------------------------
// Exports: lifecycle

export fn uit_abi_version() u32 {
    return abi_version;
}

pub export fn uit_create(cfg: ?*const UitConfig, out: ?*?*Core) c_int {
    const c_cfg = cfg orelse return UIT_EINVAL;
    const o = out orelse return UIT_EINVAL;
    if (c_cfg.abi_version != abi_version) return UIT_EVERSION;
    const gpa = gpa_default;
    const c = gpa.create(Core) catch return UIT_ENOMEM;
    c.* = .{
        .gpa = gpa,
        .threaded = .init(gpa, .{}),
        .owner = std.Thread.getCurrentId(),
        .cat = undefined,
        .tree = undefined,
        .queue = undefined,
        // In the browser a NULL wake is the platform's (`uit.wake`), for
        // a renderer in JS, which has no function pointer to give.
        .wake_fn = c_cfg.wake orelse if (web.enabled) web.platformWake else null,
        .wake_ctx = c_cfg.wake_ctx,
        .reads = .init(gpa),
    };
    const r = create(c, c_cfg);
    if (r != UIT_OK) {
        c.reads.deinit();
        c.threaded.deinit();
        gpa.destroy(c);
        return r;
    }
    o.* = c;
    return UIT_OK;
}

fn create(c: *Core, cfg: *const UitConfig) c_int {
    c.cat = types.Catalog.builtin(c.gpa) catch return UIT_ENOMEM;
    // I6: every type the renderer draws must be one the core has.
    if (cfg.types.len > 0) {
        var d: types.Diag = .{};
        _ = c.cat.checkRegistered(c.gpa, cfg.types.slice(), &d) catch |e| {
            c.cat.deinit();
            return if (e == error.OutOfMemory) UIT_ENOMEM else UIT_ETYPES;
        };
    }
    if (cfg.style_words.len > 0) c.cat.loadStyleWords(cfg.style_words.slice()) catch {
        c.cat.deinit();
        return UIT_EBADVALUE;
    };
    if (cfg.theme_tokens.len > 0) c.cat.loadThemeTokens(cfg.theme_tokens.slice()) catch {
        c.cat.deinit();
        return UIT_EBADVALUE;
    };
    c.tree = treem.Tree.create(c.gpa, c.io(), &c.cat, .{ .system_dark = cfg.system_dark != 0 }) catch {
        c.cat.deinit();
        return UIT_ENOMEM;
    };
    c.queue = .init(c.gpa, c.io());
    c.queue.wake = Core.wakeQueue;
    c.queue.wake_ctx = c;
    c.tree.terms.wake = Core.wakeQueue;
    c.tree.terms.wake_ctx = c;
    c.tree.publish() catch {};
    c.timer = web.Thread.spawn(.{}, Core.timerLoop, .{c}) catch null;
    return UIT_OK;
}

const Runner = if (web.enabled) machine_web.Runner else machine.Runner;

export fn uit_serve_fd(c: *Core, fd: c_int) c_int {
    if (comptime builtin.os.tag == .windows or web.enabled) return UIT_ENOTSUP;
    const h = c.getHost() catch return UIT_ENOMEM;
    h.serveFd(fd) catch return UIT_EIO;
    return UIT_OK;
}

/// A connection the renderer (or, in the browser, the platform) carries
/// itself. Since 6.
export fn uit_serve_conn(c: *Core, conn: ?*const UitConn) c_int {
    const cb = (conn orelse return UIT_EINVAL).*;
    const h = c.getHost() catch {
        if (cb.release) |f| f(cb.ctx);
        return UIT_ENOMEM;
    };
    const k = ninep.transport.fromUitConn(c.gpa, cb) catch |e| return switch (e) {
        error.Invalid => UIT_EINVAL,
        error.OutOfMemory => UIT_ENOMEM,
    };
    h.srv.serve(k) catch return UIT_EIO;
    return UIT_OK;
}

export fn uit_listen(c: *Core, addr: UitStr, dial: ?*UitStr) c_int {
    if (comptime builtin.os.tag == .windows) return UIT_ENOTSUP;
    if (!c.checkOwner()) return UIT_ETHREAD;
    const h = c.getHost() catch return UIT_ENOMEM;
    const ds = (if (addr.len == 0) h.privateDial() else h.listen(addr.slice())) catch |e| {
        c.err_len = if (std.fmt.bufPrint(&c.err_buf, "listen: {t}", .{e})) |m| m.len else |_| 0;
        return UIT_EIO;
    };
    if (dial) |d| d.* = UitStr.of(ds);
    return UIT_OK;
}

export fn uit_run_machine(c: *Core, args: ?*const UitMachineArgs) c_int {
    if (!c.checkOwner()) return UIT_ETHREAD;
    const a = args orelse return UIT_EINVAL;
    if (!machine.available and !web.enabled) {
        c.setText("built without h9 (-Dh9=true)");
        return UIT_ENOTSUP;
    }
    if (c.runner != null) return UIT_EINUSE;
    const h = c.getHost() catch return UIT_ENOMEM;
    if (web.enabled) {
        c.runner = machine_web.Runner.start(a, @ptrCast(c), onExit, onMachineConn) catch |e| {
            c.err_len = if (std.fmt.bufPrint(&c.err_buf, "machine: {t}", .{e})) |m| m.len else |_| 0;
            return UIT_EIO;
        };
        return UIT_OK;
    }
    const sock = h.privatePath() catch return UIT_EIO;
    c.runner = machine.Runner.start(c.gpa, a, sock, @ptrCast(c), onExit) catch |e| {
        c.err_len = if (std.fmt.bufPrint(&c.err_buf, "machine: {t}", .{e})) |s| s.len else |_| 0;
        return UIT_EIO;
    };
    // Terminal nodes' pty mode opens its pairs in this machine.
    if (comptime machine.available) c.tree.terms.pty_host = c.runner.?.ptyHost();
    return UIT_OK;
}

// ---------------------------------------------------------------------
// The renderer tree (protocols/render.md). Since 7.

fn renderHub(c: *Core, flags: u32) ?*render.hub.Hub {
    if (c.render) |h| {
        h.flags |= flags;
        return h;
    }
    c.render = render.hub.Hub.create(c, flags) catch return null;
    return c.render;
}

/// Serves the renderer tree on `addr` (as uit_listen: `unix!PATH`,
/// `tcp!HOST!PORT`); its dial string in `*dial`, valid until uit_destroy.
/// `flags`: UIT_RENDER_HOST_DRAWS when this host draws the app itself, so
/// a 9P renderer can be a mirror or a view but not the primary.
pub export fn uit_render_listen(c: *Core, addr: UitStr, flags: u32, dial: ?*UitStr) c_int {
    if (comptime builtin.os.tag == .windows or web.enabled) return UIT_ENOTSUP;
    if (!c.checkOwner()) return UIT_ETHREAD;
    const h = renderHub(c, flags) orelse return UIT_ENOMEM;
    const ds = h.listen(addr.slice()) catch |e| {
        c.err_len = if (std.fmt.bufPrint(&c.err_buf, "listen: {t}", .{e})) |m| m.len else |_| 0;
        return UIT_EIO;
    };
    if (dial) |d| d.* = UitStr.of(ds);
    return UIT_OK;
}

/// Dials a renderer tree another core serves (`unix!PATH`,
/// `tcp!HOST!PORT`) and says hello as `name` with `role` (primary, mirror
/// or view): this core's tree becomes that app's, kept by its change
/// stream in uit_pump, and the input calls go to it. Instead of
/// uit_run_machine; one per core.
pub export fn uit_render_dial(c: *Core, addr: UitStr, name: UitStr, role: UitStr) c_int {
    if (comptime builtin.os.tag == .windows or web.enabled) return UIT_ENOTSUP;
    if (!c.checkOwner()) return UIT_ETHREAD;
    if (c.remote != null) return UIT_EINVAL;
    const rs = if (role.len == 0) "mirror" else role.slice();
    c.remote = render.dial.Remote.create(c.gpa, c, addr.slice(), if (name.len == 0) "uitcore" else name.slice(), rs) catch |e| {
        c.err_len = if (std.fmt.bufPrint(&c.err_buf, "dial {s}: {t}", .{ addr.slice(), e })) |m| m.len else |_| 0;
        return UIT_EIO;
    };
    return UIT_OK;
}

/// Serves the renderer tree on a connected fd.
pub export fn uit_render_serve_fd(c: *Core, fd: c_int, flags: u32) c_int {
    if (comptime builtin.os.tag == .windows or web.enabled) return UIT_ENOTSUP;
    if (!c.checkOwner()) return UIT_ETHREAD;
    const h = renderHub(c, flags) orelse return UIT_ENOMEM;
    h.serve(ninep.transport.fromFd(fd)) catch return UIT_EIO;
    return UIT_OK;
}

/// Serves the renderer tree on a connection the host carries (the
/// browser's channels, as uit_serve_conn).
pub export fn uit_render_serve_conn(c: *Core, conn: ?*const UitConn, flags: u32) c_int {
    const cb = (conn orelse return UIT_EINVAL).*;
    const h = renderHub(c, flags) orelse {
        if (cb.release) |f| f(cb.ctx);
        return UIT_ENOMEM;
    };
    const k = ninep.transport.fromUitConn(c.gpa, cb) catch |e| return switch (e) {
        error.Invalid => UIT_EINVAL,
        error.OutOfMemory => UIT_ENOMEM,
    };
    h.serve(k) catch return UIT_EIO;
    return UIT_OK;
}

/// The names of node `h`'s set props, in the order they were first set:
/// flag words and files, `style` and `order` included when set. What a
/// document prints for the node, by name. Borrowed until the next pump.
pub export fn uit_node_props(c: *Core, h: UitNode, out: ?*?[*]const UitStr, n: ?*usize) c_int {
    const nd = c.node(h) orelse return UIT_ENOTFOUND;
    const a = c.reads.allocator();
    const Item = struct { first: u32, name: []const u8 };
    var items: std.ArrayList(Item) = .empty;
    for (nd.words.items) |w| items.append(a, .{ .first = w.first, .name = w.name }) catch return UIT_ENOMEM;
    for (nd.files.items) |f| {
        if (nd.hasWord(f.name)) continue;
        items.append(a, .{ .first = f.first, .name = f.name }) catch return UIT_ENOMEM;
    }
    std.mem.sort(Item, items.items, {}, struct {
        fn lt(_: void, x: Item, y: Item) bool {
            return x.first < y.first;
        }
    }.lt);
    const names = a.alloc(UitStr, items.items.len) catch return UIT_ENOMEM;
    for (items.items, names) |x, *y| y.* = UitStr.of(x.name);
    if (out) |o| o.* = ptrOf(UitStr, names);
    if (n) |x| x.* = names.len;
    return UIT_OK;
}

/// Registers the named themes this renderer draws (`themes` text, the
/// format of core/types/themes), replacing any registered before.
/// `theme/name` then takes their names and family names, and
/// `theme/names` lists them. Before any client: once the core serves 9P
/// (uit_serve_fd, uit_listen, uit_run_machine) it is `in use`. Since 4.
export fn uit_themes(c: *Core, text: UitStr) c_int {
    if (!c.checkOwner()) return UIT_ETHREAD;
    if (c.host != null) {
        c.setText("themes: register before serving");
        return UIT_EINUSE;
    }
    var d: types.Diag = .{};
    c.cat.loadThemes(text.slice(), &d) catch |e| {
        if (e == error.OutOfMemory) return UIT_ENOMEM;
        c.setText(d.detail());
        return UIT_EBADVALUE;
    };
    c.tree.publish() catch return UIT_ENOMEM;
    return UIT_OK;
}

/// The browser's machine dialed `$ui`.
fn onMachineConn(ctx: *anyopaque, k: ninep.transport.Conn) void {
    const c: *Core = @ptrCast(@alignCast(ctx));
    const h = c.getHost() catch return k.close();
    h.srv.serve(k) catch {};
}

/// From the machine's thread when the client ends.
fn onExit(ctx: *anyopaque, status: []const u8) void {
    setExit(@ptrCast(@alignCast(ctx)), status);
}

/// The app finished with `status` (empty: success); the next pump says so.
pub fn setExit(c: *Core, status: []const u8) void {
    c.exit_mu.lockUncancelable(c.io());
    if (c.exit_status) |s| c.gpa.free(s);
    c.exit_status = c.gpa.dupe(u8, status) catch null;
    c.exited = true;
    c.exit_mu.unlock(c.io());
    c.wake();
}

export fn uit_shutdown(c: *Core) void {
    if (c.gone.swap(true, .acq_rel)) return;
    c.queue.close();
    c.tree.bus.shutDown();
    if (c.runner) |r| r.hangup();
    if (c.render) |h| h.end();
    c.wake();
}

pub export fn uit_destroy(c: *Core) void {
    uit_shutdown(c);
    c.stopping.store(true, .release);
    if (c.timer) |t| t.join();
    // Pty mode's pairs are the machine's: closed before it goes.
    c.tree.terms.dropPtys();
    if (c.runner) |r| r.join();
    // Hangs up every connection and waits for them: nothing holds a
    // subscription or a snapshot after this.
    if (c.render) |h| h.destroy();
    if (remoteOf(c)) |r| r.destroy();
    if (c.host) |h| h.destroy();
    c.queue.deinit();
    if (c.pinned) |p| p.unref(c.gpa);
    c.styles.deinit(c.gpa);
    c.tree.destroy();
    c.cat.deinit();
    if (c.exit_status) |s| c.gpa.free(s);
    c.reads.deinit();
    c.threaded.deinit();
    c.gpa.destroy(c);
}

pub export fn uit_last_error(c: *Core) UitStr {
    return UitStr.of(c.err_buf[0..c.err_len]);
}

export fn uit_wake_renderer(c: *Core) void {
    c.wake();
}

// ---------------------------------------------------------------------
// Pump

fn ptrOf(comptime T: type, s: []const T) ?[*]const T {
    return if (s.len > 0) s.ptr else null;
}

pub export fn uit_pump(c: *Core, out: ?*UitChanges) c_int {
    if (!c.checkOwner()) return UIT_ETHREAD;
    const o = out orelse return UIT_EINVAL;
    _ = c.reads.reset(.retain_capacity);
    c.styles.clearRetainingCapacity();
    const t = c.tree;
    if (c.gone.load(.acquire) and !t.current().gone) t.appGone();
    // 9P renderers' input first, as a built-in renderer's calls would be.
    if (c.render) |h| h.runInput();
    if (remoteOf(c)) |r| r.pump();
    _ = c.queue.drain(t);
    // Terminals: what their programs wrote, fed once per pump.
    t.pumpTerms() catch {};
    if (remoteOf(c)) |r| r.termChanges() catch {};
    t.tick(monoNow(c)) catch {};
    t.publish() catch {};
    var buf: [1]u64 = undefined;
    c.timers_due.store(t.batchOpen() or t.openRequests(&buf) > 0, .release);

    // Pin what the renderer draws until the next pump.
    const now: *treem.state.State = @constCast(t.committed());
    if (c.pinned != now) {
        if (c.pinned) |p| p.unref(c.gpa);
        c.pinned = now.ref();
    }

    o.* = .{};
    const r = fillChanges(c, o);
    t.clearChanges();
    if (r != UIT_OK) return r;
    c.exit_mu.lockUncancelable(c.io());
    if (c.exited) {
        c.exited = false;
        o.exited = 1;
        o.exit_status = UitStr.of(c.reads.allocator().dupe(u8, c.exit_status orelse "") catch "");
    }
    c.exit_mu.unlock(c.io());
    if (c.render) |h| h.afterPump(o);
    return UIT_OK;
}

fn dupStr(a: Allocator, s: []const u8) Allocator.Error!UitStr {
    return UitStr.of(try a.dupe(u8, s));
}

fn fillChanges(c: *Core, o: *UitChanges) c_int {
    const a = c.reads.allocator();
    const ch = c.tree.changes() catch return UIT_ENOMEM;
    fill(a, ch, o) catch return UIT_ENOMEM;
    return UIT_OK;
}

/// The tree's changes as the C ABI reports them, allocated in `a`.
pub fn fill(a: Allocator, ch: treem.Changes, o: *UitChanges) Allocator.Error!void {
    const dirty = try a.alloc(UitStr, ch.dirty.len);
    for (ch.dirty, dirty) |d, *x| x.* = try dupStr(a, d);
    const created = try a.dupe(UitNode, ch.created);
    const removed = try a.dupe(UitNode, ch.removed);
    const props = try a.alloc(UitPropChange, ch.props.len);
    for (ch.props, props) |p, *x| x.* = .{ .node = p.node, .file = try dupStr(a, p.file) };
    const cmds = try a.alloc(UitHostCmd, ch.cmds.len);
    for (ch.cmds, cmds) |hc, *x| {
        const args = try a.alloc(UitStr, hc.ctl.words.len);
        for (hc.ctl.words, args) |w, *y| y.* = try dupStr(a, w);
        const attrs = try a.alloc(UitAttr, hc.ctl.attrs.len);
        for (hc.ctl.attrs, attrs) |at, *y| y.* = .{ .name = try dupStr(a, at.key), .value = try dupStr(a, at.value) };
        x.* = .{
            .tag = @intFromEnum(hc.tag),
            .win = try dupStr(a, hc.win),
            .node = hc.node,
            .name = try dupStr(a, hc.name),
            .ctl = .{
                .verb = try dupStr(a, hc.ctl.verb),
                .args = ptrOf(UitStr, args),
                .n_args = args.len,
                .attrs = ptrOf(UitAttr, attrs),
                .n_attrs = attrs.len,
            },
            .seq = hc.seq,
            .flag = hc.flag,
            .flag2 = hc.flag2,
            .answer = try dupStr(a, hc.answer),
        };
    }
    o.dirty_windows = ptrOf(UitStr, dirty);
    o.n_dirty = dirty.len;
    o.created = ptrOf(UitNode, created);
    o.n_created = created.len;
    o.removed = ptrOf(UitNode, removed);
    o.n_removed = removed.len;
    o.props = ptrOf(UitPropChange, props);
    o.n_props = props.len;
    o.cmds = ptrOf(UitHostCmd, cmds);
    o.n_cmds = cmds.len;
    const mirrors = try a.alloc(UitPropChange, ch.mirrors.len);
    for (ch.mirrors, mirrors) |p, *x| x.* = .{ .node = p.node, .file = try dupStr(a, p.file) };
    o.mirrors = ptrOf(UitPropChange, mirrors);
    o.n_mirrors = mirrors.len;
    const terms = try a.alloc(UitTermChange, ch.terms.len);
    for (ch.terms, terms) |tc, *x| {
        const rows = try a.dupe(u32, tc.rows);
        x.* = .{ .node = tc.node, .what = tc.what, .rows = ptrOf(u32, rows), .n_rows = rows.len };
    }
    o.terms = ptrOf(UitTermChange, terms);
    o.n_terms = terms.len;
}

// ---------------------------------------------------------------------
// Tree reads: from the state pinned at the last pump

export fn uit_windows(c: *Core, out: ?*?[*]const UitStr) usize {
    const s = c.st();
    var names: std.ArrayList(UitStr) = .empty;
    for (s.wins.items) |w| if (!w.hidden) names.append(c.reads.allocator(), UitStr.of(w.nameStr())) catch return 0;
    if (out) |o| o.* = ptrOf(UitStr, names.items);
    return names.items.len;
}

export fn uit_window_root(c: *Core, win: UitStr) UitNode {
    const w = c.st().win(win.slice()) orelse return 0;
    return w.root;
}

export fn uit_children(c: *Core, h: UitNode, out: ?*?[*]const UitNode) usize {
    const n = c.node(h) orelse return 0;
    // `order`: a child it leaves out is not drawn (core.md § Nodes).
    if (out) |o| o.* = ptrOf(UitNode, n.order.items);
    return n.order.items.len;
}

export fn uit_overlays(c: *Core, win: UitStr, out: ?*?[*]const UitNode) usize {
    const w = c.st().win(win.slice()) orelse return 0;
    if (out) |o| o.* = ptrOf(UitNode, w.open.items);
    return w.open.items.len;
}

export fn uit_type(c: *Core, h: UitNode) UitStr {
    const n = c.node(h) orelse return .{};
    return UitStr.of(n.ty.name);
}

export fn uit_path(c: *Core, h: UitNode) UitStr {
    _ = c.node(h) orelse return .{};
    const p = c.st().relPathAlloc(c.reads.allocator(), h) catch return .{};
    return UitStr.of(p);
}

export fn uit_window_of(c: *Core, h: UitNode) UitStr {
    const w = c.st().winOf(h) orelse return .{};
    return UitStr.of(w.nameStr());
}

pub export fn uit_prop(c: *Core, h: UitNode, file: UitStr, out: ?*UitStr) c_int {
    const n = c.node(h) orelse return UIT_EINVAL;
    const val = propOf(c.st(), c.reads.allocator(), n, file.slice()) orelse return 0;
    if (out) |o| o.* = UitStr.of(val);
    return 1;
}

/// A prop file's value as uit_prop reads it, or null when unset. `a`
/// holds what has to be made (a window's focus path).
pub fn propOf(st_: *const treem.state.State, a: Allocator, n: *const treem.state.Node, name: []const u8) ?[]const u8 {
    return n.stored(name) orelse wordProp(n, name) orelse winProp(st_, a, n, name);
}

/// `variant` and `size`: the node's bare word of that kind (`primary`).
fn wordProp(n: *const treem.state.Node, name: []const u8) ?[]const u8 {
    const kind: types.WordKind = if (std.mem.eql(u8, name, "variant")) .variant else if (std.mem.eql(u8, name, "size")) .size else return null;
    for (n.words.items) |w| if (w.kind == kind) return w.name;
    return null;
}

/// A window's props read through its root (`title`, `size`, `state`,
/// `focus`), unless the root has its own file of that name.
fn winProp(s: *const treem.state.State, a: Allocator, n: *const treem.state.Node, name: []const u8) ?[]const u8 {
    if (n.parent != 0) return null;
    const w = s.winOfRoot(n.id) orelse return null;
    if (std.mem.eql(u8, name, "state")) return @tagName(w.shownState());
    if (std.mem.eql(u8, name, "focus")) {
        if (w.focus == 0) return null;
        return s.relPathAlloc(a, w.focus) catch null;
    }
    return w.prop(name);
}

// ---- style

fn parseColor(s: []const u8) ?u32 {
    if (s.len < 2 or s[0] != '#') return null;
    const hex = s[1..];
    var v: u32 = switch (hex.len) {
        6, 8 => std.fmt.parseInt(u32, hex, 16) catch return null,
        3, 4 => blk: {
            var x: u32 = 0;
            for (hex) |ch| {
                const d = std.fmt.charToDigit(ch, 16) catch return null;
                x = (x << 8) | (d * 17);
            }
            break :blk x;
        },
        else => return null,
    };
    if (hex.len == 6 or hex.len == 3) v = (v << 8) | 0xff;
    return v;
}

/// A theme token's value for the mode in effect: the app's `theme/tokens`
/// first, then the named theme's palette, then the catalog's.
fn tokenText(c: *Core, name: []const u8) ?[]const u8 {
    return tokenOf(c.st(), &c.cat, name);
}

/// A token's value as uit_token_text reads it, for state `s`.
pub fn tokenOf(s: *const treem.state.State, cat: *const types.Catalog, name: []const u8) ?[]const u8 {
    if (s.token(name)) |v| return v;
    for (cat.theme_tokens) |t| if (std.mem.eql(u8, t.name, name)) return s.tokenValue(t);
    if (types.style.valueToken(name)) |v| return s.valueTokenValue(v);
    return null;
}

fn styleArg(c: *Core, kind: types.style.ArgKind, x: []const u8) UitStyleArg {
    if (parseColor(x)) |v| return .{ .kind = UIT_ARG_RGBA, .rgba = v };
    if (kind == .color or kind == .shadow) if (tokenText(c, x)) |tv| {
        if (parseColor(tv)) |v| return .{ .kind = UIT_ARG_RGBA, .rgba = v, .text = UitStr.of(x) };
    };
    if (kind == .text or kind == .variant or kind == .size) return .{ .kind = UIT_ARG_TEXT, .text = UitStr.of(x) };
    if (std.mem.endsWith(u8, x, "%")) {
        if (std.fmt.parseFloat(f32, x[0 .. x.len - 1])) |f| return .{ .kind = UIT_ARG_PERCENT, .a = f } else |_| {}
    }
    if (std.mem.endsWith(u8, x, "rem")) {
        if (std.fmt.parseFloat(f32, x[0 .. x.len - 3])) |f| return .{ .kind = UIT_ARG_REM, .a = f } else |_| {}
    }
    if (std.mem.endsWith(u8, x, "px")) {
        if (std.fmt.parseFloat(f32, x[0 .. x.len - 2])) |f| return .{ .kind = UIT_ARG_PX, .a = f } else |_| {}
    }
    if (std.fmt.parseFloat(f32, x)) |f| return .{ .kind = if (kind == .number) UIT_ARG_NUMBER else UIT_ARG_PX, .a = f } else |_| {}
    // A length token (`radius`).
    if (tokenText(c, x)) |tv| if (std.fmt.parseFloat(f32, tv)) |f| return .{ .kind = UIT_ARG_PX, .a = f, .text = UitStr.of(x) } else |_| {};
    return .{ .kind = UIT_ARG_TEXT, .text = UitStr.of(x) };
}

/// The node's variant and size words (`primary`, `sm`) first, as
/// base-state words with no args, then its `style` file's words.
fn buildStyle(c: *Core, n: *const treem.state.Node) ![]const UitStyleWord {
    const a = c.reads.allocator();
    const words = try types.style.parse(a, n.value("style"));
    var nw: usize = 0;
    for (n.words.items) |w| if (w.kind != .flag) {
        nw += 1;
    };
    const all = try a.alloc(UitStyleWord, nw + words.len);
    var i: usize = 0;
    for (n.words.items) |w| if (w.kind != .flag) {
        all[i] = .{ .name = UitStr.of(w.name) };
        i += 1;
    };
    const out = all[nw..];
    for (words, out) |w, *o| {
        const kind: types.style.ArgKind = if (c.cat.styleWord(w.name)) |e| e.arg else .length;
        const args = try a.alloc(UitStyleArg, w.args.len);
        for (w.args, args) |x, *y| y.* = styleArg(c, kind, x);
        var state: u32 = UIT_STATE_BASE;
        if (w.state) |s| state = switch (s) {
            .hover => UIT_STATE_HOVER,
            .active => UIT_STATE_ACTIVE,
            .focus => UIT_STATE_FOCUS,
            .disabled => UIT_STATE_DISABLED,
            .@"drop-over" => UIT_STATE_DROP_OVER,
        };
        var group: []const u8 = w.group orelse "";
        if (w.group_hover) |g| {
            state = UIT_STATE_GROUP_HOVER;
            group = g;
        }
        o.* = .{ .name = UitStr.of(w.name), .state = state, .group = UitStr.of(group), .args = ptrOf(UitStyleArg, args), .n_args = args.len };
    }
    return all;
}

export fn uit_style(c: *Core, h: UitNode, out: ?*?[*]const UitStyleWord, n_out: ?*usize) c_int {
    const n = c.node(h) orelse return UIT_EINVAL;
    const ws = c.styles.get(h) orelse blk: {
        const built = buildStyle(c, n) catch |e| return if (e == error.OutOfMemory) UIT_ENOMEM else UIT_EBADVALUE;
        c.styles.put(c.gpa, h, built) catch return UIT_ENOMEM;
        break :blk built;
    };
    if (out) |o| o.* = ptrOf(UitStyleWord, ws);
    if (n_out) |k| k.* = ws.len;
    return UIT_OK;
}

// ---- data files, keys, menus, theme

export fn uit_lines(c: *Core, h: UitNode, file: UitStr, out: ?*UitLines) c_int {
    const n = c.node(h) orelse return UIT_EINVAL;
    const a = c.reads.allocator();
    var lines: std.ArrayList(UitLine) = .empty;
    var it = std.mem.splitScalar(u8, n.value(file.slice()), '\n');
    while (it.next()) |raw| {
        var l = std.mem.trimEnd(u8, raw, "\r");
        if (l.len == 0) continue;
        var indent: u32 = 0;
        while (true) {
            if (std.mem.startsWith(u8, l, "  ")) {
                l = l[2..];
            } else if (l[0] == '\t' and std.mem.indexOfScalar(u8, l[1..], '\t') == null and l.len > 1 and l[1] == '\t') {
                l = l[1..];
            } else break;
            indent += 1;
            if (l.len == 0) break;
        }
        const fs = proto.lines.fields(a, l, null) catch |e| return if (e == error.OutOfMemory) UIT_ENOMEM else UIT_EBADVALUE;
        const strs = a.alloc(UitStr, fs.len) catch return UIT_ENOMEM;
        for (fs, strs) |f, *s| s.* = UitStr.of(f);
        lines.append(a, .{ .fields = ptrOf(UitStr, strs), .n_fields = strs.len, .indent = indent }) catch return UIT_ENOMEM;
    }
    if (out) |o| o.* = .{ .lines = ptrOf(UitLine, lines.items), .n = lines.items.len };
    return UIT_OK;
}

export fn uit_keys(c: *Core, out: ?*?[*]const UitKeyBinding, n: ?*usize) c_int {
    const a = c.reads.allocator();
    var ks: std.ArrayList(UitKeyBinding) = .empty;
    var it = std.mem.splitScalar(u8, treem.state.Blob.str(c.st().keys), '\n');
    while (it.next()) |l| {
        if (std.mem.trim(u8, l, " \t\r").len == 0) continue;
        const b = proto.lines.KeyBinding.parse(a, l, null) catch continue;
        const stroke = std.mem.join(a, " ", b.keys) catch return UIT_ENOMEM;
        ks.append(a, .{ .keystroke = UitStr.of(stroke), .action = UitStr.of(b.action), .context = UitStr.of(b.context() orelse ""), .global = @intFromBool(b.global) }) catch return UIT_ENOMEM;
    }
    if (out) |o| o.* = ptrOf(UitKeyBinding, ks.items);
    if (n) |x| x.* = ks.items.len;
    return UIT_OK;
}

export fn uit_menu_bar(c: *Core, out: ?*?[*]const UitStr) usize {
    const a = c.reads.allocator();
    var names: std.ArrayList(UitStr) = .empty;
    var it = std.mem.tokenizeAny(u8, treem.state.Blob.str(c.st().bar), " \t\r\n");
    while (it.next()) |w| names.append(a, UitStr.of(w)) catch return 0;
    if (out) |o| o.* = ptrOf(UitStr, names.items);
    return names.items.len;
}

export fn uit_menu(c: *Core, name: UitStr, out: ?*?[*]const UitMenuItem, n: ?*usize) c_int {
    const a = c.reads.allocator();
    const m = c.st().menu(name.slice()) orelse return UIT_ENOTFOUND;
    const ls = proto.lines.parseMenu(a, m.val.bytes, null) catch |e| return if (e == error.OutOfMemory) UIT_ENOMEM else UIT_EBADVALUE;
    const items = a.alloc(UitMenuItem, ls.len) catch return UIT_ENOMEM;
    for (ls, items) |l, *o| {
        const check: i32 = if (l.attr("check")) |v|
            (if (std.mem.eql(u8, v, "on")) 1 else if (std.mem.eql(u8, v, "mixed")) 2 else 0)
        else
            -1;
        const off = if (l.attr("enabled")) |v| std.mem.eql(u8, v, "off") else false;
        o.* = .{
            .kind = switch (l.kind) {
                .item => UIT_MENU_ITEM,
                .sep => UIT_MENU_SEP,
                .sub => UIT_MENU_SUB,
            },
            .depth = @intCast(l.depth),
            .id = UitStr.of(if (l.kind == .sub) "-" else if (l.id.len == 0) "-" else l.id),
            .label = UitStr.of(l.attr("label") orelse ""),
            .key = UitStr.of(l.attr("key") orelse ""),
            .icon = UitStr.of(l.attr("icon") orelse ""),
            .role = UitStr.of(l.attr("role") orelse ""),
            .menu = UitStr.of(if (l.kind == .sub) l.attr("menu") orelse l.id else ""),
            .enabled = @intFromBool(!off),
            .check = check,
        };
    }
    if (out) |o| o.* = ptrOf(UitMenuItem, items);
    if (n) |x| x.* = items.len;
    return UIT_OK;
}

pub const UIT_MENU_ITEM: u32 = 0;
pub const UIT_MENU_SEP: u32 = 1;
pub const UIT_MENU_SUB: u32 = 2;

pub export fn uit_asset(c: *Core, name: UitStr, out: ?*UitStr) c_int {
    const m = c.st().asset(name.slice()) orelse return 0;
    if (out) |o| o.* = UitStr.of(m.val.bytes);
    return 1;
}

pub export fn uit_theme_dark(c: *Core) u32 {
    return @intFromBool(c.st().dark());
}

export fn uit_token(c: *Core, name: UitStr, rgba: ?*u32) c_int {
    const v = parseColor(tokenText(c, name.slice()) orelse return 0) orelse return 0;
    if (rgba) |r| r.* = v;
    return 1;
}

/// Any token's value for the current mode as text, as `theme/tokens` reads
/// it: a color (`#0b5cff`) or a look token (`radius 6`, `font-family
/// system`, `shadow off`). Borrowed until the next pump. Since 5.
pub export fn uit_token_text(c: *Core, name: UitStr, out: ?*UitStr) c_int {
    const v = tokenText(c, name.slice()) orelse return 0;
    if (out) |o| o.* = UitStr.of(v);
    return 1;
}

// ---------------------------------------------------------------------
// Input: applied to the tree at once (reads stay on the pinned state);
// what changed is reported by the next pump.

fn input(c: *Core) ?c_int {
    if (!c.checkOwner()) return UIT_ETHREAD;
    if (c.gone.load(.acquire) or c.tree.current().gone) return UIT_EGONE;
    return null;
}

/// The remote core this one draws (uit_render_dial); never in the browser
/// or on Windows, where it can't dial.
fn remoteOf(c: *Core) ?*render.dial.Remote {
    if (comptime builtin.os.tag == .windows or web.enabled) return null;
    return c.remote;
}

/// An input call queued for a remote core (uit_render_dial).
fn sent(c: *Core, r: anyerror!void) c_int {
    r catch |e| {
        c.err_len = if (std.fmt.bufPrint(&c.err_buf, "render dial: {t}", .{e})) |m| m.len else |_| 0;
        return if (e == error.OutOfMemory) UIT_ENOMEM else UIT_EINVAL;
    };
    return UIT_OK;
}

fn done(c: *Core, r: anyerror!void) c_int {
    r catch |e| return c.fail(e);
    c.wake();
    return UIT_OK;
}

fn attrsOf(a: Allocator, attrs: ?[*]const UitAttr, n: usize) Allocator.Error![]proto.ctl.Attr {
    const out = try a.alloc(proto.ctl.Attr, n);
    if (n > 0) for (attrs.?[0..n], out) |x, *o| {
        o.* = .{ .key = x.name.slice(), .value = x.value.slice() };
    };
    return out;
}

pub export fn uit_emit(c: *Core, h: UitNode, name: UitStr, attrs: ?[*]const UitAttr, n: usize) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return sent(c, rm.emit(h, name.slice(), if (n > 0) attrs.?[0..n] else &.{}));
    if (h != 0 and c.tree.current().node(h) == null) return UIT_EINVAL;
    const as = attrsOf(c.gpa, attrs, n) catch return UIT_ENOMEM;
    defer c.gpa.free(as);
    _ = c.tree.emit(.{ .name = name.slice(), .node = h, .attrs = as }) catch |e| return c.fail(e);
    return UIT_OK;
}

pub export fn uit_request(c: *Core, h: UitNode, name: UitStr, attrs: ?[*]const UitAttr, n: usize, default_answer: UitStr) u64 {
    if (input(c) != null) return 0;
    if (remoteOf(c)) |rm| return rm.request(h, name.slice(), if (n > 0) attrs.?[0..n] else &.{}, default_answer.slice()) catch |e| {
        _ = c.fail(e);
        return 0;
    };
    const as = attrsOf(c.gpa, attrs, n) catch return 0;
    defer c.gpa.free(as);
    const seq = c.tree.request(.{ .name = name.slice(), .node = h, .attrs = as }, default_answer.slice()) catch |e| {
        _ = c.fail(e);
        return 0;
    };
    c.wake();
    return seq;
}

pub export fn uit_mirror(c: *Core, h: UitNode, file: UitStr, value: UitStr) c_int {
    if (input(c)) |r| return r;
    // Drawn at once from the local tree, and sent: the app hears it there.
    if (remoteOf(c)) |rm| if (sent(c, rm.mirror(h, file.slice(), value.slice())) != UIT_OK) return UIT_EINVAL;
    return done(c, c.tree.mirror(h, file.slice(), value.slice()));
}

pub export fn uit_bounds(c: *Core, h: UitNode, x: f32, y: f32, w: f32, hh: f32) c_int {
    if (input(c)) |r| return r;
    const b: [4]i64 = .{ @intFromFloat(@round(x)), @intFromFloat(@round(y)), @intFromFloat(@round(w)), @intFromFloat(@round(hh)) };
    if (remoteOf(c)) |rm| rm.bounds(h, b) catch {};
    c.tree.setBounds(h, b) catch |e| return c.fail(e);
    return UIT_OK;
}

pub export fn uit_frame_drawn(c: *Core, win: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| if (rm.primary) rm.winLine("frame", if (win.len == 0) "main" else win.slice()) catch {};
    return done(c, c.tree.frameDrawn(if (win.len == 0) null else win.slice()));
}

pub export fn uit_window_closed(c: *Core, win: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return sent(c, rm.winLine("closed", win.slice()));
    return done(c, c.tree.windowClosed(win.slice()));
}

pub export fn uit_key(c: *Core, win: UitStr, keystroke: UitStr, focused: UitNode) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| {
        const bound = c.tree.keyBound(win.slice(), keystroke.slice(), focused) catch |e| return c.fail(e);
        if (!bound) {
            // A focused terminal's program gets it, encoded by the app's
            // core: say which node is focused.
            const st_ = c.st();
            const at = if (focused != 0) focused else if (st_.win(win.slice())) |w| w.focus else 0;
            if (at == 0 or !isTermNode(c, at)) return 0;
            const p = st_.relPathAlloc(c.reads.allocator(), at) catch return UIT_ENOMEM;
            if (sent(c, rm.key(win.slice(), keystroke.slice(), p)) != UIT_OK) return UIT_EIO;
            return 1;
        }
        if (sent(c, rm.key(win.slice(), keystroke.slice(), null)) != UIT_OK) return UIT_EIO;
        return 1;
    }
    const hit = c.tree.key(win.slice(), keystroke.slice(), focused) catch |e| return c.fail(e);
    return @intFromBool(hit);
}

pub export fn uit_menu_action(c: *Core, id: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return sent(c, rm.menu(id.slice()));
    return done(c, c.tree.menuAction(id.slice()));
}

pub export fn uit_tray_action(c: *Core, tray: UitStr, id: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c) != null) return UIT_ENOTSUP;
    return done(c, c.tree.trayAction(tray.slice(), id.slice()));
}

pub export fn uit_system_dark(c: *Core, dark: u32) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| rm.appearance(dark != 0) catch {};
    return done(c, c.tree.systemDark(dark != 0));
}

pub const UIT_DRAG_START: u32 = 0;
pub const UIT_DRAG_OVER: u32 = 1;
pub const UIT_DRAG_DROP: u32 = 2;
pub const UIT_DRAG_END: u32 = 3;

/// Transfer layer (transfer.md).
///
/// START: client node `node` (`on` has `drag`) starts a drag. The core
/// makes `drag/N` offering the node's `drag-types`, sends `dragstart`, and
/// returns N in `*drag`.
///
/// DROP: a drag is dropped on `node` at `x,y`. With `drag` 0 it comes from
/// the platform, and `attrs` are its offer: each `file=HOST-PATH` becomes a
/// read-only file handle (`$ui/file/ID`) and an item of type `file`, and
/// any other `TYPE=BYTES` (`text=`, `uri=`, `html=`) one representation.
/// Host paths never reach the client. With `drag` N it is START's drag.
/// Either way an `item=ID` attr is not offer data: it names the part of
/// the target under the pointer (a `tree`'s row) and goes on the request.
/// The core sends the `drop` request (`drag=N types=... pt=X,Y [item=ID]`) and
/// returns its seq in `*drag` (0 when the default applied at once); the
/// answer, `accept` or `refuse` (the default), comes back as
/// UIT_CMD_ANSWER. A refused drop releases the handles it made.
///
/// END: START's drag ended, `result=dropped|cancelled`. The core sends
/// `dragend` (with the `op=` its target accepted) and drops `drag/N`.
///
/// OVER is the renderer's own business (`drop-over` style).
pub export fn uit_drag(c: *Core, msg: ?*const UitDragMsg, drag: ?*u64) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c) != null) return UIT_ENOTSUP;
    const m = msg orelse return UIT_EINVAL;
    const as = attrsOf(c.gpa, m.attrs, m.n_attrs) catch return UIT_ENOMEM;
    defer c.gpa.free(as);
    var arena: std.heap.ArenaAllocator = .init(c.gpa);
    defer arena.deinit();
    const a = arena.allocator();
    const t = c.tree;
    switch (m.kind) {
        UIT_DRAG_START => {
            const n = t.dragStart(0, m.node) catch |e| return c.fail(e);
            const nb = std.fmt.allocPrint(a, "{d}", .{n}) catch return UIT_ENOMEM;
            _ = t.emit(.{ .name = "dragstart", .node = m.node, .attrs = &.{.{ .key = "drag", .value = nb }} }) catch |e| return c.fail(e);
            if (drag) |d| d.* = n;
        },
        UIT_DRAG_DROP => {
            var n = m.drag;
            if (n == 0) {
                for (as) |x| {
                    if (std.mem.eql(u8, x.key, "item")) continue;
                    if (std.mem.eql(u8, x.key, "file")) {
                        // A path the host can't read is left out of the offer.
                        const id = t.files.addHost(x.value) catch |e| switch (e) {
                            error.OutOfMemory => return UIT_ENOMEM,
                            else => continue,
                        };
                        n = t.dragFile(n, id) catch |e| return c.fail(e);
                    } else if (treem.path.typeId(x.key)) {
                        n = t.dragData(n, x.key, x.value) catch |e| return c.fail(e);
                    }
                }
                // Nothing the client could read: no drop.
                if (n == 0) return UIT_EINVAL;
            }
            var all = [_]proto.ctl.Attr{
                .{ .key = "drag", .value = std.fmt.allocPrint(a, "{d}", .{n}) catch return UIT_ENOMEM },
                .{ .key = "types", .value = t.dragTypes(a, n) catch return UIT_ENOMEM },
                .{ .key = "pt", .value = std.fmt.allocPrint(a, "{d},{d}", .{ @as(i64, @intFromFloat(@round(m.x))), @as(i64, @intFromFloat(@round(m.y))) }) catch return UIT_ENOMEM },
                undefined,
            };
            // `item=`: the part of the target under the pointer (a tree's
            // row), passed through for the client.
            var na: usize = 3;
            for (as) |x| if (std.mem.eql(u8, x.key, "item")) {
                all[3] = .{ .key = "item", .value = x.value };
                na = 4;
            };
            const seq = t.request(.{ .name = "drop", .node = m.node, .attrs = all[0..na] }, "refuse") catch |e| return c.fail(e);
            if (drag) |d| d.* = seq;
        },
        UIT_DRAG_END => {
            var result: []const u8 = "cancelled";
            for (as) |x| if (std.mem.eql(u8, x.key, "result")) {
                result = x.value;
            };
            const op = t.takeDragOp(m.drag);
            var ev: [3]proto.ctl.Attr = undefined;
            ev[0] = .{ .key = "drag", .value = std.fmt.allocPrint(a, "{d}", .{m.drag}) catch return UIT_ENOMEM };
            ev[1] = .{ .key = "result", .value = result };
            var ne: usize = 2;
            if (op) |o| if (std.mem.eql(u8, result, "dropped")) {
                ev[2] = .{ .key = "op", .value = o };
                ne = 3;
            };
            if (m.node != 0 and t.st.node(m.node) != null)
                _ = t.emit(.{ .name = "dragend", .node = m.node, .attrs = ev[0..ne] }) catch |e| return c.fail(e);
            t.dragDone(m.drag) catch |e| return c.fail(e);
        },
        UIT_DRAG_OVER => {},
        else => return UIT_EINVAL,
    }
    c.wake();
    return UIT_OK;
}

// ---------------------------------------------------------------------
// Terminal nodes (ABI 9): the engine's cells (tree/term.zig), or in a core
// that draws a remote app, the stream's (render/termview.zig).

const termm = treem.term;
const engine = @import("term/engine.zig");
const termview = render.termview;

/// The node's live terminal, owner thread; null with UIT_EINVAL set when
/// `h` isn't one.
fn termOf(c: *Core, h: UitNode) ?*termm.Term {
    const t = c.tree.terms.owned(h) orelse {
        c.setText("bad value: not a terminal");
        return null;
    };
    return t;
}

/// Rows `first .. first+n-1` of a live terminal, clipped to its grid, as
/// the C ABI hands them, in `a`. The render stream's encoder reads the
/// same.
pub fn termRows(a: Allocator, t: *termm.Term, first: u32, n: u32) Allocator.Error![]UitTermRow {
    const rows: u32 = t.eng.size().rows;
    const lo = @min(first, rows);
    const hi: u32 = @intCast(@min(@as(u64, first) + n, rows));
    const out = try a.alloc(UitTermRow, hi - lo);
    for (out, lo..) |*o, y| {
        try t.eng.row(@intCast(y), &t.row_buf);
        const r = &t.row_buf;
        const runs = try a.alloc(UitTermRun, r.runs.items.len);
        for (r.runs.items, runs) |x, *u| u.* = .{
            .col = x.col,
            .width = x.width,
            .style = x.style,
            .selected = @intFromBool(x.selected),
            .text = UitStr.of(try a.dupe(u8, r.runText(x))),
        };
        o.* = .{ .y = @intCast(y), .runs = ptrOf(UitTermRun, runs), .n_runs = runs.len };
    }
    return out;
}

/// A live terminal's style table from id `first`, in `a`.
pub fn termStyles(a: Allocator, t: *termm.Term, first: usize) Allocator.Error![]UitTermStyle {
    const all = t.eng.styles();
    const from = @min(first, all.len);
    const out = try a.alloc(UitTermStyle, all.len - from);
    for (all[from..], out) |s, *o| o.* = .{
        .fg = s.fg,
        .bg = s.bg,
        .underline_color = s.underline_color,
        .flags = @as(u16, @bitCast(s.flags)),
        .underline = @intFromEnum(s.underline),
    };
    return out;
}

/// A live terminal's cursor and grid size.
pub fn termCursor(t: *termm.Term) UitTermCursor {
    const cur = t.eng.cursor();
    const sz = t.eng.size();
    return .{
        .x = cur.x,
        .y = cur.y,
        .shape = @intFromEnum(cur.shape),
        .visible = @intFromBool(cur.visible),
        .blink = @intFromBool(cur.blink),
        .cols = sz.cols,
        .rows = sz.rows,
    };
}

pub export fn uit_term_rows(c: *Core, h: UitNode, first: u32, n: u32, out: ?*?[*]const UitTermRow, n_out: ?*usize) c_int {
    if (out) |o| o.* = null;
    if (n_out) |o| o.* = 0;
    if (!c.checkOwner()) return UIT_ETHREAD;
    const rows = if (remoteOf(c)) |rm| blk: {
        if (!isTermNode(c, h)) return UIT_EINVAL;
        const v = rm.rep.views.get(h) orelse return UIT_OK;
        break :blk v.rowsOut(c.reads.allocator(), first, n) catch return UIT_ENOMEM;
    } else blk: {
        const t = termOf(c, h) orelse return UIT_EINVAL;
        break :blk termRows(c.reads.allocator(), t, first, n) catch return UIT_ENOMEM;
    };
    if (out) |o| o.* = ptrOf(UitTermRow, rows);
    if (n_out) |o| o.* = rows.len;
    return UIT_OK;
}

pub export fn uit_term_styles(c: *Core, h: UitNode, out: ?*?[*]const UitTermStyle, n: ?*usize) c_int {
    if (out) |o| o.* = null;
    if (n) |o| o.* = 0;
    if (!c.checkOwner()) return UIT_ETHREAD;
    const styles: []const UitTermStyle = if (remoteOf(c)) |rm| blk: {
        if (!isTermNode(c, h)) return UIT_EINVAL;
        const v = rm.rep.views.get(h) orelse return UIT_OK;
        break :blk v.styles.items;
    } else blk: {
        const t = termOf(c, h) orelse return UIT_EINVAL;
        break :blk termStyles(c.reads.allocator(), t, 0) catch return UIT_ENOMEM;
    };
    if (out) |o| o.* = ptrOf(UitTermStyle, styles);
    if (n) |o| o.* = styles.len;
    return UIT_OK;
}

fn isTermNode(c: *Core, h: UitNode) bool {
    const nd = c.st().node(h) orelse return false;
    return std.mem.eql(u8, nd.ty.name, termm.type_name);
}

pub export fn uit_term_cursor(c: *Core, h: UitNode, out: ?*UitTermCursor) c_int {
    const o = out orelse return UIT_EINVAL;
    o.* = .{};
    if (!c.checkOwner()) return UIT_ETHREAD;
    if (remoteOf(c)) |rm| {
        if (!isTermNode(c, h)) return UIT_EINVAL;
        if (rm.rep.views.get(h)) |v| o.* = v.cur;
        return UIT_OK;
    }
    const t = termOf(c, h) orelse return UIT_EINVAL;
    o.* = termCursor(t);
    return UIT_OK;
}

/// A remote terminal's input line: `term-*` on `input`.
fn termLine(c: *Core, rm: *render.dial.Remote, h: UitNode, in: render.term.Input) c_int {
    if (!isTermNode(c, h)) return UIT_EINVAL;
    const st = c.st();
    const n = st.node(h).?;
    const w = st.winOfRoot(n.root) orelse return UIT_EINVAL;
    const p = st.relPathAlloc(c.reads.allocator(), h) catch return UIT_ENOMEM;
    var x = in;
    switch (x) {
        inline else => |*v| {
            v.win = w.nameStr();
            v.node = p;
        },
    }
    return sent(c, rm.termInput(x));
}

pub export fn uit_term_resize(c: *Core, h: UitNode, cols: u32, rows: u32, cell_w_px: u32, cell_h_px: u32) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return termLine(c, rm, h, .{ .resize = .{ .win = "", .node = "", .cols = cols, .rows = rows, .cell_w_px = cell_w_px, .cell_h_px = cell_h_px } });
    return done(c, c.tree.termResize(h, cols, rows, cell_w_px, cell_h_px));
}

pub export fn uit_term_mouse(c: *Core, h: UitNode, m: ?*const UitTermMouse) c_int {
    if (input(c)) |r| return r;
    const mm = m orelse return UIT_EINVAL;
    if (remoteOf(c)) |rm| return termLine(c, rm, h, .{ .mouse = .{ .win = "", .node = "", .m = mm.* } });
    const em = termMouseOf(mm.*) orelse return UIT_EINVAL;
    const took = c.tree.termMouse(h, em) catch |e| return c.fail(e);
    c.wake();
    return @intFromBool(took);
}

/// A UitTermMouse as the engine takes it; null for an unknown action or
/// button.
pub fn termMouseOf(mm: UitTermMouse) ?engine.Mouse {
    const clamp = struct {
        fn f(v: u32) u16 {
            return @intCast(@min(v, std.math.maxInt(u16)));
        }
    }.f;
    return .{
        .action = std.enums.fromInt(engine.MouseAction, mm.action) orelse return null,
        .button = std.enums.fromInt(engine.MouseButton, mm.button) orelse return null,
        .col = clamp(mm.col),
        .row = clamp(mm.row),
        .mods = @bitCast(@as(u8, @truncate(mm.mods & 0xf))),
        .clicks = @intCast(@min(@max(mm.clicks, 1), 3)),
    };
}

pub export fn uit_term_scroll(c: *Core, h: UitNode, lines: i32) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return termLine(c, rm, h, .{ .scroll = .{ .win = "", .node = "", .lines = lines } });
    const took = c.tree.termScroll(h, lines) catch |e| return c.fail(e);
    c.wake();
    return @intFromBool(took);
}

pub export fn uit_term_text(c: *Core, h: UitNode, text: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return termLine(c, rm, h, .{ .text = .{ .win = "", .node = "", .text = text.slice() } });
    return done(c, c.tree.termText(h, text.slice()));
}

pub export fn uit_term_paste(c: *Core, h: UitNode, text: UitStr) c_int {
    if (input(c)) |r| return r;
    if (remoteOf(c)) |rm| return termLine(c, rm, h, .{ .paste = .{ .win = "", .node = "", .text = text.slice() } });
    return done(c, c.tree.termPaste(h, text.slice()));
}

// ---------------------------------------------------------------------

test "header and abi.zig agree on the version and the constants" {
    const h = @embedFile("uitcore.h");
    try std.testing.expect(std.mem.indexOf(u8, h, std.fmt.comptimePrint("#define UIT_ABI_VERSION {d}u", .{abi_version})) != null);
    const consts = .{
        .{ "UIT_EINVAL = -1", UIT_EINVAL },           .{ "UIT_ENOTSUP = -7", UIT_ENOTSUP },
        .{ "UIT_ETYPES = -11", UIT_ETYPES },          .{ "UIT_CMD_WINDOW = 1", UIT_CMD_WINDOW },
        .{ "UIT_CMD_THEME_LOAD = 14", UIT_CMD_THEME_LOAD }, .{ "UIT_CMD_ASSETS = 15", UIT_CMD_ASSETS }, .{ "UIT_ARG_TEXT = 6", UIT_ARG_TEXT },
        .{ "UIT_CMD_APP_CTL = 16", UIT_CMD_APP_CTL },
        .{ "UIT_STATE_GROUP_HOVER = 6", UIT_STATE_GROUP_HOVER },
        .{ "UIT_TERM_UNDERLINE_DASHED = 5", 5 },       .{ "UIT_TERM_CURSOR_BLOCK_HOLLOW = 3", 3 },
        .{ "UIT_TERM_MOVE = 2", UIT_TERM_MOVE },       .{ "UIT_TERM_BUTTON_RIGHT = 3", UIT_TERM_BUTTON_RIGHT },
    };
    // The #define bit constants.
    const defines = .{
        .{ "UIT_TERM_ROWS", UIT_TERM_ROWS },           .{ "UIT_TERM_ALL", UIT_TERM_ALL },
        .{ "UIT_TERM_CURSOR", UIT_TERM_CURSOR },       .{ "UIT_TERM_STYLES", UIT_TERM_STYLES },
        .{ "UIT_TERM_STYLES_RESET", UIT_TERM_STYLES_RESET }, .{ "UIT_TERM_SIZE", UIT_TERM_SIZE },
        .{ "UIT_TERM_BOLD", UIT_TERM_BOLD },           .{ "UIT_TERM_FAINT", UIT_TERM_FAINT },
        .{ "UIT_TERM_ITALIC", UIT_TERM_ITALIC },       .{ "UIT_TERM_INVERSE", UIT_TERM_INVERSE },
        .{ "UIT_TERM_STRIKE", UIT_TERM_STRIKE },       .{ "UIT_TERM_BLINK", UIT_TERM_BLINK },
        .{ "UIT_TERM_INVISIBLE", UIT_TERM_INVISIBLE }, .{ "UIT_TERM_OVERLINE", UIT_TERM_OVERLINE },
        .{ "UIT_TERM_MOD_SHIFT", UIT_TERM_MOD_SHIFT }, .{ "UIT_TERM_MOD_ALT", UIT_TERM_MOD_ALT },
        .{ "UIT_TERM_MOD_CTRL", UIT_TERM_MOD_CTRL },   .{ "UIT_TERM_MOD_SUPER", UIT_TERM_MOD_SUPER },
    };
    inline for (defines) |d| {
        const want = std.fmt.comptimePrint("#define {s} ", .{d[0]});
        const at = std.mem.indexOf(u8, h, want) orelse return error.TestUnexpectedResult;
        var rest = std.mem.trimStart(u8, h[at + want.len ..], " ");
        rest = rest[0 .. std.mem.indexOfScalar(u8, rest, 'u') orelse return error.TestUnexpectedResult];
        try std.testing.expectEqual(@as(u32, d[1]), try std.fmt.parseInt(u32, rest, 10));
    }
    // UitTermStyle.flags is term.engine.Flags as bits.
    const Flags = @import("term/engine.zig").Flags;
    try std.testing.expectEqual(UIT_TERM_BOLD, @as(u16, @bitCast(Flags{ .bold = true })));
    try std.testing.expectEqual(UIT_TERM_OVERLINE, @as(u16, @bitCast(Flags{ .overline = true })));
    try std.testing.expectEqual(UIT_TERM_INVERSE, @as(u16, @bitCast(Flags{ .inverse = true })));
    inline for (consts) |k| {
        try std.testing.expect(std.mem.indexOf(u8, h, k[0]) != null);
        try std.testing.expectEqual(std.fmt.parseInt(i64, k[0][std.mem.lastIndexOfScalar(u8, k[0], ' ').? + 1 ..], 10) catch unreachable, @as(i64, k[1]));
    }
}


test "terminal calls: cells, input and changes (ABI 9)" {
    const tt = std.testing;
    const core = try testCore();
    defer uit_destroy(core);
    // Not a terminal: EINVAL.
    var rows: ?[*]const UitTermRow = null;
    var n: usize = 7;
    try tt.expectEqual(UIT_EINVAL, uit_term_rows(core, 1, 0, 24, &rows, &n));
    try tt.expectEqual(@as(usize, 0), n);

    try write(core, "win/main/ctl", "new terminal sh");
    const root = uit_window_root(core, UitStr.lit("main"));
    var kids: ?[*]const UitNode = null;
    _ = uit_children(core, root, &kids);
    const sh = kids.?[0];
    try tt.expectEqualStrings("terminal", uit_type(core, sh).slice());

    // What the program writes to `out` is fed at the next pump.
    const t = core.tree.terms.get(sh).?;
    defer t.unref();
    try t.write("hi\r\nthere");
    var ch: UitChanges = .{};
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqual(@as(usize, 1), ch.n_terms);
    try tt.expectEqual(sh, ch.terms.?[0].node);
    try tt.expect(ch.terms.?[0].what & UIT_TERM_ROWS != 0);
    try tt.expectEqual(UIT_OK, uit_term_rows(core, sh, 0, 3, &rows, &n));
    try tt.expectEqual(@as(usize, 3), n);
    try tt.expectEqualStrings("hi", rows.?[0].runs.?[0].text.slice());
    try tt.expectEqualStrings("there", rows.?[1].runs.?[0].text.slice());
    try tt.expectEqual(@as(usize, 0), rows.?[2].n_runs);
    var cur: UitTermCursor = .{};
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 5), cur.x);
    try tt.expectEqual(@as(u32, 1), cur.y);
    try tt.expectEqual(@as(u32, 80), cur.cols);
    var styles: ?[*]const UitTermStyle = null;
    try tt.expectEqual(UIT_OK, uit_term_styles(core, sh, &styles, &n));
    try tt.expectEqual(@as(usize, 1), n);
    try tt.expectEqual(@as(u32, 0), styles.?[0].fg);
    // The node's screen reads the same.
    var arena: std.heap.ArenaAllocator = .init(tt.allocator);
    defer arena.deinit();
    try tt.expectEqualStrings("hi\nthere\n", (try t.readFile(arena.allocator(), "screen")).?);

    // Rows past the grid are clipped.
    try tt.expectEqual(UIT_OK, uit_term_rows(core, sh, 23, 5, &rows, &n));
    try tt.expectEqual(@as(usize, 1), n);

    // A resize changes the grid and sends `resize`.
    try tt.expectEqual(UIT_OK, uit_term_resize(core, sh, 40, 10, 8, 16));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expect(ch.terms.?[0].what & UIT_TERM_SIZE != 0);
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 40), cur.cols);
    try tt.expectEqual(@as(u32, 10), cur.rows);
    try tt.expectEqualStrings("40\n", (try t.readFile(arena.allocator(), "cols")).?);

    // Keys: a focused terminal's program gets an unbound stroke, encoded.
    const r = try t.openKeys();
    defer r.close();
    try tt.expectEqual(@as(c_int, 1), uit_key(core, UitStr.lit("main"), UitStr.lit("ctrl-c"), sh));
    try tt.expectEqual(@as(c_int, 1), uit_key(core, UitStr.lit("main"), UitStr.lit("up"), sh));
    try tt.expectEqual(UIT_OK, uit_term_text(core, sh, UitStr.lit("日本")));
    var buf: [64]u8 = undefined;
    const got = try r.read(&buf);
    try tt.expectEqualStrings("\x03\x1b[A日本", buf[0..got]);
    // A bound stroke is the app's, not the program's.
    try write(core, "keys", "ctrl-s save");
    try tt.expectEqual(@as(c_int, 1), uit_key(core, UitStr.lit("main"), UitStr.lit("ctrl-s"), sh));
    // No mouse mode in the stand-in: a drag selects.
    var m: UitTermMouse = .{ .action = UIT_TERM_PRESS, .button = UIT_TERM_BUTTON_LEFT, .col = 0, .row = 1 };
    try tt.expectEqual(@as(c_int, 0), uit_term_mouse(core, sh, &m));
    m = .{ .action = UIT_TERM_MOVE, .button = UIT_TERM_BUTTON_LEFT, .col = 2, .row = 1 };
    try tt.expectEqual(@as(c_int, 0), uit_term_mouse(core, sh, &m));
    m = .{ .action = UIT_TERM_RELEASE, .button = UIT_TERM_BUTTON_LEFT, .col = 2, .row = 1 };
    try tt.expectEqual(@as(c_int, 0), uit_term_mouse(core, sh, &m));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("the", (try t.readFile(arena.allocator(), "selection")).?);
    try tt.expectEqual(UIT_OK, uit_term_rows(core, sh, 1, 1, &rows, &n));
    try tt.expectEqual(@as(u32, 1), rows.?[0].runs.?[0].selected);
    try tt.expectEqual(@as(c_int, 0), uit_term_scroll(core, sh, -3));

    // Verbs: write draws, reset clears.
    try write(core, "win/main/sh/ctl", "write ' again'");
    try tt.expectEqualStrings("hi\nthere again\n", (try t.readFile(arena.allocator(), "screen")).?);
    try write(core, "win/main/sh/ctl", "reset");
    try tt.expectEqualStrings("", (try t.readFile(arena.allocator(), "screen")).?);

    // Removing the node ends its streams.
    try write(core, "win/main/ctl", "delete sh");
    try tt.expectEqual(@as(usize, 0), try r.read(&buf));
    try tt.expectError(error.Gone, t.write("x"));
    try tt.expectEqual(UIT_EINVAL, uit_term_cursor(core, sh, &cur));
}

test "terminal fixed grid: gridcols and gridrows over the renderer's fit" {
    const tt = std.testing;
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "win/main/ctl", "new terminal sh");
    const root = uit_window_root(core, UitStr.lit("main"));
    var kids: ?[*]const UitNode = null;
    _ = uit_children(core, root, &kids);
    const sh = kids.?[0];
    const t = core.tree.terms.get(sh).?;
    defer t.unref();
    var arena: std.heap.ArenaAllocator = .init(tt.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    var ch: UitChanges = .{};
    var cur: UitTermCursor = .{};

    // The renderer fits 100x30.
    try tt.expectEqual(UIT_OK, uit_term_resize(core, sh, 100, 30, 8, 16));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("100\n", (try t.readFile(a, "cols")).?);

    // The app fixes the grid: the engine takes it, with a resize event.
    try write(core, "win/main/ctl", "set sh gridcols=80 gridrows=24");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 80), cur.cols);
    try tt.expectEqual(@as(u32, 24), cur.rows);
    try tt.expectEqualStrings("80\n", (try t.readFile(a, "cols")).?);
    try tt.expectEqualStrings("24\n", (try t.readFile(a, "rows")).?);

    // The renderer's fit no longer moves it.
    try tt.expectEqual(UIT_OK, uit_term_resize(core, sh, 120, 40, 8, 16));
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 80), cur.cols);
    try tt.expectEqual(@as(u32, 24), cur.rows);

    // One dimension fixed: the other follows the fit.
    try write(core, "win/main/ctl", "set sh gridrows=0");
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 80), cur.cols);
    try tt.expectEqual(@as(u32, 40), cur.rows);

    // Cleared: back to the renderer's last fit.
    try write(core, "win/main/ctl", "set sh gridcols=0");
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, sh, &cur));
    try tt.expectEqual(@as(u32, 120), cur.cols);

    // Out of range is refused like any number prop.
    var ack: treem.Ack = .{};
    try core.queue.push(.{ .write = .{ .session = 1, .path = "win/main/ctl", .data = "set sh gridcols=5000" } }, &ack);
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expect(ack.done and !ack.ok);

    // A terminal made with a fixed grid starts at it.
    try write(core, "win/main/ctl", "new terminal t2 gridcols=132 gridrows=50");
    _ = uit_children(core, root, &kids);
    try tt.expectEqual(UIT_OK, uit_term_cursor(core, kids.?[1], &cur));
    try tt.expectEqual(@as(u32, 132), cur.cols);
    try tt.expectEqual(@as(u32, 50), cur.rows);
}

test "terminal input (T7): mouse modes, paste, copy, OSC 52, focus reports" {
    const tt = std.testing;
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "win/main/ctl", "new terminal sh");
    const root = uit_window_root(core, UitStr.lit("main"));
    var kids: ?[*]const UitNode = null;
    _ = uit_children(core, root, &kids);
    const sh = kids.?[0];
    const t = core.tree.terms.get(sh).?;
    defer t.unref();
    const r = try t.openKeys();
    defer r.close();
    var buf: [256]u8 = undefined;
    var ch: UitChanges = .{};
    var arena: std.heap.ArenaAllocator = .init(tt.allocator);
    defer arena.deinit();
    const a = arena.allocator();

    // The program turns on button tracking with SGR reports, bracketed
    // paste and focus reports.
    try t.write("one two three\r\n\x1b[?1002;1006;2004;1004h");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));

    // Under a mouse mode a press goes to the program, not the selection.
    var m: UitTermMouse = .{ .action = UIT_TERM_PRESS, .button = UIT_TERM_BUTTON_LEFT, .col = 4, .row = 0, .mods = UIT_TERM_MOD_CTRL };
    try tt.expectEqual(@as(c_int, 1), uit_term_mouse(core, sh, &m));
    m = .{ .action = UIT_TERM_MOVE, .button = UIT_TERM_BUTTON_LEFT, .col = 6, .row = 0 };
    try tt.expectEqual(@as(c_int, 1), uit_term_mouse(core, sh, &m));
    m = .{ .action = UIT_TERM_RELEASE, .button = UIT_TERM_BUTTON_LEFT, .col = 6, .row = 0 };
    try tt.expectEqual(@as(c_int, 1), uit_term_mouse(core, sh, &m));
    // A plain move under 1002 is taken but not reported.
    m = .{ .action = UIT_TERM_MOVE, .col = 7, .row = 0 };
    try tt.expectEqual(@as(c_int, 1), uit_term_mouse(core, sh, &m));
    // The wheel too, at the pointer's last cell.
    try tt.expectEqual(@as(c_int, 1), uit_term_scroll(core, sh, -1));
    var n = try r.read(&buf);
    try tt.expectEqualStrings("\x1b[<16;5;1M\x1b[<32;7;1M\x1b[<0;7;1m\x1b[<64;8;1M", buf[0..n]);
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("", (try t.readFile(a, "selection")).?);

    // A paste from the renderer is bracketed.
    try tt.expectEqual(UIT_OK, uit_term_paste(core, sh, UitStr.lit("ls\nwc")));
    n = try r.read(&buf);
    try tt.expectEqualStrings("\x1b[200~ls\nwc\x1b[201~", buf[0..n]);
    // The `paste` verb is the same.
    try write(core, "win/main/sh/ctl", "paste hi");
    n = try r.read(&buf);
    try tt.expectEqualStrings("\x1b[200~hi\x1b[201~", buf[0..n]);

    // Focus reports: the window's focus coming to the node and leaving.
    try write(core, "win/main/focus", "sh");
    n = try r.read(&buf);
    try tt.expectEqualStrings("\x1b[I", buf[0..n]);
    try write(core, "win/main/focus", "");
    n = try r.read(&buf);
    try tt.expectEqualStrings("\x1b[O", buf[0..n]);

    // OSC 52 puts the text on the clipboard, as a `clip` write would:
    // the clipboard host command, and a trace line naming the terminal.
    try t.write("\x1b]52;c;Y29waWVk\x07");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("copied", treem.state.Blob.str(core.st().clip));
    var saw = false;
    if (ch.cmds) |cs| for (cs[0..ch.n_cmds]) |hc| {
        saw = saw or hc.tag == UIT_CMD_CLIPBOARD;
    };
    try tt.expect(saw);
    // Reads, the primary selection and bad base64 are refused.
    try t.write("\x1b]52;c;?\x07\x1b]52;p;eA==\x07\x1b]52;c;!!\x07");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("copied", treem.state.Blob.str(core.st().clip));

    // With mouse tracking off, a drag selects and the copy keystroke puts
    // the selection on the clipboard instead of reaching the program.
    try t.write("\x1b[?1002l");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    m = .{ .action = UIT_TERM_PRESS, .button = UIT_TERM_BUTTON_LEFT, .col = 4, .row = 0, .clicks = 2 };
    try tt.expectEqual(@as(c_int, 0), uit_term_mouse(core, sh, &m));
    m.action = UIT_TERM_RELEASE;
    try tt.expectEqual(@as(c_int, 0), uit_term_mouse(core, sh, &m));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("two", (try t.readFile(a, "selection")).?);
    try tt.expectEqual(@as(c_int, 1), uit_key(core, UitStr.lit("main"), UitStr.lit("ctrl-shift-c"), sh));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqualStrings("two", treem.state.Blob.str(core.st().clip));
    // ctrl-c is still the program's interrupt.
    try tt.expectEqual(@as(c_int, 1), uit_key(core, UitStr.lit("main"), UitStr.lit("ctrl-c"), sh));
    n = try r.read(&buf);
    try tt.expectEqualStrings("\x03", buf[0..n]);

    // Scrollback: the wheel moves the view without a mouse mode, and new
    // output snaps it back to the bottom.
    try t.write("\r\n" ** 30 ++ "end");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expectEqual(@as(c_int, 0), uit_term_scroll(core, sh, -5));
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expect(std.mem.indexOf(u8, (try t.readFile(a, "screen")).?, "end") == null);
    try t.write("!");
    try tt.expectEqual(UIT_OK, uit_pump(core, &ch));
    try tt.expect(std.mem.indexOf(u8, (try t.readFile(a, "screen")).?, "end!") != null);
}

fn testCore() !*Core {
    var c: ?*Core = null;
    const cfg: UitConfig = .{ .abi_version = abi_version, .types = .{}, .style_words = .{}, .theme_tokens = .{}, .system_dark = 0, .wake = null, .wake_ctx = null };
    try std.testing.expectEqual(UIT_OK, uit_create(&cfg, &c));
    return c.?;
}

fn write(c: *Core, path: []const u8, data: []const u8) !void {
    var ack: treem.Ack = .{};
    try c.queue.push(.{ .write = .{ .session = 1, .path = path, .data = data } }, &ack);
    var ch: UitChanges = .{};
    try std.testing.expectEqual(UIT_OK, uit_pump(c, &ch));
    try std.testing.expect(ack.done);
    if (!ack.ok) {
        std.debug.print("{s}: {s}\n", .{ path, ack.text() });
        return error.TestUnexpectedResult;
    }
}

test "a pump applies queued ops and reports what changed" {
    const core = try testCore();
    defer uit_destroy(core);
    try core.queue.push(.{ .write = .{ .session = 1, .path = "win/main/ctl", .data = "new text n text=0 : text-3xl" } }, null);
    var ch: UitChanges = .{};
    try std.testing.expectEqual(UIT_OK, uit_pump(core, &ch));
    try std.testing.expectEqual(@as(usize, 1), ch.n_created);
    try std.testing.expectEqual(UIT_CMD_WINDOW, ch.cmds.?[0].tag);
    try std.testing.expectEqualStrings("main", ch.cmds.?[0].win.slice());
    var kids: ?[*]const UitNode = null;
    try std.testing.expectEqual(@as(usize, 1), uit_children(core, uit_window_root(core, UitStr.lit("main")), &kids));
    var v: UitStr = .{};
    try std.testing.expectEqual(@as(c_int, 1), uit_prop(core, kids.?[0], UitStr.lit("text"), &v));
    try std.testing.expectEqualStrings("0", v.slice());
    try std.testing.expectEqualStrings("text", uit_type(core, kids.?[0]).slice());
    try std.testing.expectEqualStrings("n", uit_path(core, kids.?[0]).slice());
    var ws: ?[*]const UitStyleWord = null;
    var nw: usize = 0;
    try std.testing.expectEqual(UIT_OK, uit_style(core, kids.?[0], &ws, &nw));
    try std.testing.expectEqual(@as(usize, 1), nw);
    try std.testing.expectEqualStrings("text-3xl", ws.?[0].name.slice());
    // Variant and size words come first, and read as props.
    try write(core, "win/main/ctl", "new button go label=Greet primary : w-full");
    _ = uit_children(core, uit_window_root(core, UitStr.lit("main")), &kids);
    try std.testing.expectEqual(UIT_OK, uit_style(core, kids.?[1], &ws, &nw));
    try std.testing.expectEqual(@as(usize, 2), nw);
    try std.testing.expectEqualStrings("primary", ws.?[0].name.slice());
    try std.testing.expectEqual(@as(usize, 0), ws.?[0].n_args);
    try std.testing.expectEqualStrings("w-full", ws.?[1].name.slice());
    try std.testing.expectEqual(@as(c_int, 1), uit_prop(core, kids.?[1], UitStr.lit("variant"), &v));
    try std.testing.expectEqualStrings("primary", v.slice());
}

test "reads stay on the pinned state while input changes the tree" {
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "win/main/ctl", "new input in\nnew div d");
    const root = uit_window_root(core, UitStr.lit("main"));
    var kids: ?[*]const UitNode = null;
    _ = uit_children(core, root, &kids);
    const in = kids.?[0];
    try std.testing.expectEqual(UIT_OK, uit_mirror(core, in, UitStr.lit("value"), UitStr.lit("typed")));
    var v: UitStr = .{};
    try std.testing.expectEqual(@as(c_int, 0), uit_prop(core, in, UitStr.lit("value"), &v));
    var ch: UitChanges = .{};
    try std.testing.expectEqual(UIT_OK, uit_pump(core, &ch));
    // The renderer's own mirror isn't reported back to it.
    try std.testing.expectEqual(@as(usize, 0), ch.n_props);
    try std.testing.expectEqual(@as(c_int, 1), uit_prop(core, in, UitStr.lit("value"), &v));
    try std.testing.expectEqualStrings("typed", v.slice());
    // order leaves d out: not drawn
    try write(core, "win/main/order", "in");
    try std.testing.expectEqual(@as(usize, 1), uit_children(core, root, &kids));
}

test "window props, lines, overlays, menus, keys, tokens" {
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "ctl", "window main title=Hello size=640,480");
    const root = uit_window_root(core, UitStr.lit("main"));
    var v: UitStr = .{};
    try std.testing.expectEqual(@as(c_int, 1), uit_prop(core, root, UitStr.lit("title"), &v));
    try std.testing.expectEqualStrings("Hello", v.slice());
    try write(core, "win/main/ctl", "new table t\nnew dialog over/dlg title=Hi");
    try write(core, "win/main/t/rows", "1\ta\t10\n2\tb\t20\n");
    var kids: ?[*]const UitNode = null;
    _ = uit_children(core, root, &kids);
    var ls: UitLines = undefined;
    try std.testing.expectEqual(UIT_OK, uit_lines(core, kids.?[0], UitStr.lit("rows"), &ls));
    try std.testing.expectEqual(@as(usize, 2), ls.n);
    try std.testing.expectEqual(@as(usize, 3), ls.lines.?[1].n_fields);
    try std.testing.expectEqualStrings("b", ls.lines.?[1].fields.?[1].slice());
    var ov: ?[*]const UitNode = null;
    try std.testing.expectEqual(@as(usize, 0), uit_overlays(core, UitStr.lit("main"), &ov));
    try write(core, "win/main/over/dlg/ctl", "open");
    try std.testing.expectEqual(@as(usize, 1), uit_overlays(core, UitStr.lit("main"), &ov));
    try std.testing.expectEqualStrings("dialog", uit_type(core, ov.?[0]).slice());
    try write(core, "keys", "cmd-s save context=editor\n");
    var kb: ?[*]const UitKeyBinding = null;
    var nk: usize = 0;
    try std.testing.expectEqual(UIT_OK, uit_keys(core, &kb, &nk));
    try std.testing.expectEqual(@as(usize, 1), nk);
    try std.testing.expectEqualStrings("editor", kb.?[0].context.slice());
    try write(core, "menu/file", "item save label=Save key=cmd-s\nsep\nsub recent label=Recent\n  item r1 label=a.txt\n");
    try write(core, "menu/bar", "file\n");
    var bar: ?[*]const UitStr = null;
    try std.testing.expectEqual(@as(usize, 1), uit_menu_bar(core, &bar));
    var mi: ?[*]const UitMenuItem = null;
    var nm: usize = 0;
    try std.testing.expectEqual(UIT_OK, uit_menu(core, UitStr.lit("file"), &mi, &nm));
    try std.testing.expectEqual(@as(usize, 4), nm);
    try std.testing.expectEqual(UIT_MENU_SUB, mi.?[2].kind);
    try std.testing.expectEqual(@as(u32, 1), mi.?[3].depth);
    try write(core, "asset/logo", "<svg/>");
    var av: UitStr = .{};
    try std.testing.expectEqual(@as(c_int, 1), uit_asset(core, UitStr.lit("logo"), &av));
    try std.testing.expectEqualStrings("<svg/>", av.slice());
    try std.testing.expectEqual(@as(c_int, 0), uit_asset(core, UitStr.lit("nope"), &av));
    try write(core, "theme/tokens", "primary #0b5cff");
    var rgba: u32 = 0;
    try std.testing.expectEqual(@as(c_int, 1), uit_token(core, UitStr.lit("primary"), &rgba));
    try std.testing.expectEqual(@as(u32, 0x0b5cffff), rgba);
}

test "uit_themes registers palettes that uit_token resolves through" {
    const core = try testCore();
    defer uit_destroy(core);
    try std.testing.expectEqual(UIT_EBADVALUE, uit_themes(core, UitStr.lit("theme A\n")));
    try std.testing.expectEqual(UIT_OK, uit_themes(core, UitStr.lit("theme Deep\n\tmode dark\n\tfamily Sea\n\tprimary #102030\n")));
    try write(core, "theme/name", "Sea");
    var ch: UitChanges = .{};
    try std.testing.expectEqual(UIT_OK, uit_pump(core, &ch));
    try std.testing.expectEqual(@as(u32, 1), uit_theme_dark(core));
    var rgba: u32 = 0;
    try std.testing.expectEqual(@as(c_int, 1), uit_token(core, UitStr.lit("primary"), &rgba));
    try std.testing.expectEqual(@as(u32, 0x102030ff), rgba);
    var tv: UitStr = .{};
    try std.testing.expectEqual(@as(c_int, 1), uit_token_text(core, UitStr.lit("primary"), &tv));
    try std.testing.expectEqualStrings("#102030", tv.slice());
    try std.testing.expectEqual(@as(c_int, 1), uit_token_text(core, UitStr.lit("font-family"), &tv));
    try std.testing.expectEqualStrings("system", tv.slice());
    try write(core, "theme/tokens", "spacing 6");
    _ = uit_pump(core, &ch);
    try std.testing.expectEqual(@as(c_int, 1), uit_token_text(core, UitStr.lit("spacing"), &tv));
    try std.testing.expectEqualStrings("6", tv.slice());
    try std.testing.expectEqual(@as(c_int, 0), uit_token_text(core, UitStr.lit("nope"), &tv));
    // Once serving, the set is fixed.
    if (builtin.os.tag == .windows) return;
    var dial: UitStr = .{};
    try std.testing.expectEqual(UIT_OK, uit_listen(core, .{}, &dial));
    try std.testing.expectEqual(UIT_EINUSE, uit_themes(core, UitStr.lit("")));
}

test "requests: a tab close answered by the client" {
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "win/main/ctl", "new tabs tabs\nnew tab tabs/a");
    const s = try core.tree.bus.subscribe(.app);
    defer s.close();
    const tabs = core.tree.current().child(uit_window_root(core, UitStr.lit("main")), "tabs").?;
    const a = core.tree.current().child(tabs, "a").?;
    const seq = uit_request(core, a, UitStr.lit("close"), null, 0, UitStr.lit("close"));
    try std.testing.expect(seq != 0);
    var buf: [64]u8 = undefined;
    const line = try std.fmt.bufPrint(&buf, "close seq={d}", .{seq});
    try write(core, "win/main/tabs/a/ctl", line);
    try std.testing.expect(core.tree.current().child(tabs, "a") == null);
}

test "a drop's item= names the row under the pointer and isn't offered" {
    const core = try testCore();
    defer uit_destroy(core);
    try write(core, "win/main/ctl", "new tree files");
    try write(core, "win/main/files/drop", "text");
    const s = try core.tree.bus.subscribe(.app);
    defer s.close();
    var buf: [512]u8 = undefined;
    _ = s.tryRead(&buf); // resync
    const files = core.tree.current().child(uit_window_root(core, UitStr.lit("main")), "files").?;
    const attrs = [_]UitAttr{
        .{ .name = UitStr.lit("text"), .value = UitStr.lit("hello") },
        .{ .name = UitStr.lit("item"), .value = UitStr.lit("/src/docs") },
    };
    const m: UitDragMsg = .{ .kind = UIT_DRAG_DROP, .drag = 0, .node = files, .x = 4, .y = 30, .attrs = &attrs, .n_attrs = attrs.len };
    var seq: u64 = 0;
    try std.testing.expectEqual(UIT_OK, uit_drag(core, &m, &seq));
    const n = s.tryRead(&buf).?;
    const line = buf[0..n];
    try std.testing.expect(std.mem.startsWith(u8, line, "drop - files "));
    try std.testing.expect(std.mem.indexOf(u8, line, " types=text ") != null);
    try std.testing.expect(std.mem.indexOf(u8, line, " item=/src/docs") != null);
}

test "extern layouts match the header's (64-bit)" {
    if (@sizeOf(usize) != 8) return error.SkipZigTest;
    // The sizes `zig cc` gives uitcore.h; renderer/gpui's uitcore-sys
    // checks the same numbers on the Rust side.
    const want = .{
        .{ UitStr, 16 },        .{ UitAttr, 32 },      .{ UitConfig, 80 },      .{ UitMachineArgs, 120 },
        .{ UitPropChange, 24 }, .{ UitCtl, 48 },       .{ UitHostCmd, 128 },    .{ UitChanges, 136 },
        .{ UitStyleArg, 32 },   .{ UitStyleWord, 56 }, .{ UitLine, 24 },        .{ UitKeyBinding, 56 },
        .{ UitMenuItem, 112 },  .{ UitDragMsg, 48 },    .{ UitConn, 40 },
        .{ UitTermChange, 24 }, .{ UitTermStyle, 20 }, .{ UitTermRun, 32 },     .{ UitTermRow, 24 },
        .{ UitTermCursor, 28 }, .{ UitTermMouse, 24 },
    };
    inline for (want) |w| try std.testing.expectEqual(@as(usize, w[1]), @sizeOf(w[0]));
    try std.testing.expectEqual(@as(usize, 64), @offsetOf(UitConfig, "wake"));
    try std.testing.expectEqual(@as(usize, 96), @offsetOf(UitHostCmd, "seq"));
    try std.testing.expectEqual(@as(usize, 120), @offsetOf(UitChanges, "terms"));
    try std.testing.expectEqual(@as(usize, 16), @offsetOf(UitTermRun, "text"));
}

test "a 9P client writes and reads through the ABI's pump" {
    if (builtin.os.tag == .windows) return error.SkipZigTest;
    const core = try testCore();
    defer uit_destroy(core);
    var dial: UitStr = .{};
    try std.testing.expectEqual(UIT_OK, uit_listen(core, .{}, &dial));
    const Cl = struct {
        done: std.atomic.Value(bool) = .init(false),
        got: [64]u8 = undefined,
        n: usize = 0,
        failed: bool = false,
        fn run(s: *@This(), d: []const u8) void {
            defer s.done.store(true, .release);
            s.go(d) catch {
                s.failed = true;
            };
        }
        fn go(s: *@This(), d: []const u8) !void {
            const a = std.heap.page_allocator;
            var cl = try ninep.Client.init(a, try ninep.transport.dial(d));
            defer cl.deinit();
            try cl.version();
            const root = try cl.attach();
            try cl.put(root, "win/main/ctl", "new text a text=hi\n");
            const v = try cl.get(a, root, "win/main/a/text");
            defer a.free(v);
            @memcpy(s.got[0..v.len], v);
            s.n = v.len;
        }
    };
    var cl: Cl = .{};
    const th = try std.Thread.spawn(.{}, Cl.run, .{ &cl, dial.slice() });
    var ch: UitChanges = .{};
    while (!cl.done.load(.acquire)) {
        _ = uit_pump(core, &ch);
        core.io().sleep(.fromMilliseconds(1), .awake) catch {};
    }
    th.join();
    try std.testing.expect(!cl.failed);
    try std.testing.expectEqualStrings("hi\n", cl.got[0..cl.n]);
}

test "a 9P client through uit_serve_conn, a connection the renderer carries" {
    if (builtin.os.tag == .windows) return error.SkipZigTest;
    const core = try testCore();
    defer uit_destroy(core);
    // The renderer's side: a socket pair end behind UitConn's callbacks.
    const Carried = struct {
        fd: c_int,
        hung: u32 = 0,
        released: std.atomic.Value(u32) = .init(0),
        fn read(ctx: ?*anyopaque, buf: [*]u8, n: usize) callconv(.c) isize {
            const s: *@This() = @ptrCast(@alignCast(ctx));
            return std.c.read(s.fd, buf, n);
        }
        fn write(ctx: ?*anyopaque, buf: [*]const u8, n: usize) callconv(.c) c_int {
            const s: *@This() = @ptrCast(@alignCast(ctx));
            var off: usize = 0;
            while (off < n) {
                const w = std.c.write(s.fd, buf + off, n - off);
                if (w <= 0) return -1;
                off += @intCast(w);
            }
            return 0;
        }
        fn hangup(ctx: ?*anyopaque) callconv(.c) void {
            const s: *@This() = @ptrCast(@alignCast(ctx));
            s.hung += 1;
            _ = std.c.shutdown(s.fd, 2);
        }
        fn release(ctx: ?*anyopaque) callconv(.c) void {
            const s: *@This() = @ptrCast(@alignCast(ctx));
            _ = std.c.close(s.fd);
            _ = s.released.fetchAdd(1, .acq_rel);
        }
    };
    const pr = try ninep.transport.pair();
    var carried: Carried = .{ .fd = pr[0].fd };
    const conn: UitConn = .{ .read = Carried.read, .write = Carried.write, .hangup = Carried.hangup, .release = Carried.release, .ctx = &carried };
    try std.testing.expectEqual(UIT_OK, uit_serve_conn(core, &conn));
    // Once serving, themes are fixed, as after uit_listen.
    try std.testing.expectEqual(UIT_EINUSE, uit_themes(core, UitStr.lit("")));
    const Cl = struct {
        done: std.atomic.Value(bool) = .init(false),
        got: [64]u8 = undefined,
        n: usize = 0,
        failed: bool = false,
        fn run(s: *@This(), k: ninep.transport.Conn) void {
            defer s.done.store(true, .release);
            s.go(k) catch {
                s.failed = true;
            };
        }
        fn go(s: *@This(), k: ninep.transport.Conn) !void {
            const a = std.heap.page_allocator;
            var cl = try ninep.Client.init(a, k);
            defer cl.deinit();
            try cl.version();
            const root = try cl.attach();
            try cl.put(root, "win/main/ctl", "new text a text=carried\n");
            const v = try cl.get(a, root, "win/main/a/text");
            defer a.free(v);
            @memcpy(s.got[0..v.len], v);
            s.n = v.len;
        }
    };
    var cl: Cl = .{};
    const th = try std.Thread.spawn(.{}, Cl.run, .{ &cl, pr[1] });
    var ch: UitChanges = .{};
    while (!cl.done.load(.acquire)) {
        _ = uit_pump(core, &ch);
        core.io().sleep(.fromMilliseconds(1), .awake) catch {};
    }
    th.join();
    try std.testing.expect(!cl.failed);
    try std.testing.expectEqualStrings("carried\n", cl.got[0..cl.n]);
    // The client hung up: the core releases the connection once.
    var tries: usize = 0;
    while (carried.released.load(.acquire) == 0 and tries < 2000) : (tries += 1) core.io().sleep(.fromMilliseconds(1), .awake) catch {};
    try std.testing.expectEqual(@as(u32, 1), carried.released.load(.acquire));
}

test "uit_serve_conn: a connection without read or write is refused and released" {
    const core = try testCore();
    defer uit_destroy(core);
    const R = struct {
        var n: u32 = 0;
        fn release(_: ?*anyopaque) callconv(.c) void {
            n += 1;
        }
    };
    const conn: UitConn = .{ .release = R.release };
    try std.testing.expectEqual(UIT_EINVAL, uit_serve_conn(core, &conn));
    try std.testing.expectEqual(@as(u32, 1), R.n);
    try std.testing.expectEqual(UIT_EINVAL, uit_serve_conn(core, null));
}
