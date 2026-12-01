//! uitree: the GPUI renderer's binary. Everything but drawing is the core
//! (libuitcore, Zig); this only parses its flags and
//! hands control to GPUI.
//!
//!     uitree [-k] [-t title] [-a ADDR] [--root DIR] [-d SRC[:DST]]... [-m ADDR:DST]... [-e NAME=VALUE]... [-C DIR] [--net MODE] [--h9 FLAG]... [--bench N] prog [args...]
//!
//! The app runs in h9 with $ui mounted at /mnt/ui. `--root` is h9's
//! (default $H9ROOT, else the built-in root). `-d` adds an h9 mount:
//! `-d ALPINE:#L` gives the app a Linux view, where $ui is /9/mnt/ui.
//! `-m ADDR:DST` mounts the 9P server at ADDR (`unix!PATH`,
//! `tcp!HOST!PORT`, or h9's `unix:///PATH`) on DST in the app's
//! namespace before it starts, as $ui is on /mnt/ui.
//! `-e` sets a variable in the app's environment. `-C DIR` starts the app
//! in DIR (default: the current directory). `--net MODE` is h9's
//! network policy (`outbound`, the default; `enable`, which lets the app
//! serve on the host's ports; `disable`), and `--h9 FLAG` passes another
//! h9 sandbox flag as h9 spells it (`--h9 --net-allow=tcp!*!443`). `--bench N` builds an
//! N-node tree instead of running an app, measures the per-frame cost of
//! reading it through the ABI, prints it and exits. `-k` keeps the
//! window open after the program exits. `-a ADDR` also serves $ui on
//! ADDR (`unix!PATH`, `tcp!HOST!PORT`) for clients outside the app's
//! machine, and prints `uitree: listening on DIAL` to standard error, as
//! uitree-headless -a does.

fn main() {
    let mut args = std::env::args().skip(1);
    let mut opts = host::Options::default();
    let mut rest = Vec::new();
    while let Some(a) = args.next() {
        match a.as_str() {
            "-t" => opts.title = args.next(),
            "-k" => opts.keep = true,
            "-a" => opts.listen = args.next(),
            "--root" => opts.root = args.next(),
            "-d" | "--dir" => opts.dirs.extend(args.next()),
            // A 9P server's address, as -a takes it, and where it goes: the
            // core mounts it in the app's namespace, as it does $ui.
            "-m" | "--mount" => opts.dirs.extend(args.next()),
            "-e" | "--env" => opts.env.extend(args.next()),
            "-C" => opts.cwd = args.next(),
            "--net" => opts.h9_flags.extend(args.next().map(|m| format!("--net={m}"))),
            "--h9" => opts.h9_flags.extend(args.next()),
            "--bench" => opts.bench = args.next().and_then(|n| n.parse().ok()),
            "-h" | "--help" => {
                eprintln!("usage: uitree [-k] [-t title] [-a ADDR] [--root DIR] [-d SRC[:DST]] [-m ADDR:DST] [-e NAME=VALUE] [-C DIR] [--net MODE] [--h9 FLAG] [--bench N] prog [args...]");
                std::process::exit(2);
            }
            _ => {
                rest.push(a);
                rest.extend(args.by_ref());
            }
        }
    }
    if rest.is_empty() && opts.bench.is_none() && std::env::var_os("UITREE_HOST_APP").is_none() {
        eprintln!("usage: uitree [-k] [-t title] [-a ADDR] [--root DIR] [-d SRC[:DST]] [-m ADDR:DST] [-e NAME=VALUE] [-C DIR] [--net MODE] [--h9 FLAG] [--bench N] prog [args...]");
        std::process::exit(2);
    }
    opts.root = opts.root.or_else(|| std::env::var("H9ROOT").ok().filter(|r| !r.is_empty()));
    opts.argv = rest;
    std::process::exit(host::run(opts));
}
