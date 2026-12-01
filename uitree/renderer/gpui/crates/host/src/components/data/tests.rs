//! W6c render tests: the data display group on GPUI's test platform.

use gpui::{Modifiers, MouseButton, MouseDownEvent, MouseUpEvent, TestAppContext, point, px};

use crate::testing::Harness;

const R: &str = "win/main";

fn window(cx: &mut TestAppContext) -> Harness {
    let mut h = Harness::new(cx);
    h.ctl("", "window main title=Test size=600,1400");
    h.ctl("win/main", "show");
    h.write(&format!("{R}/style"), "v-flex size-full p=8 gap=4");
    h
}

fn tsv(s: &str) -> String {
    s.replace('|', "\t")
}

fn has(lines: &[String], start: &str, parts: &[&str]) -> bool {
    lines
        .iter()
        .any(|l| l.starts_with(start) && parts.iter().all(|p| l.contains(p)))
}

/// Clicks a window point (`count` 2 for a double click).
fn click_at(h: &mut Harness, x: f32, y: f32, count: usize) {
    let mut v = h.visual("main");
    let p = point(px(x), px(y));
    v.simulate_mouse_move(p, None, Modifiers::none());
    for n in 1..=count {
        v.simulate_event(MouseDownEvent {
            position: p,
            modifiers: Modifiers::none(),
            button: MouseButton::Left,
            click_count: n,
            first_mouse: false,
        });
        v.simulate_event(MouseUpEvent {
            position: p,
            modifiers: Modifiers::none(),
            button: MouseButton::Left,
            click_count: n,
        });
    }
    h.settle();
}

#[gpui::test]
fn every_data_type_renders(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(
        R,
        "new list l selectable=on : h=80\n\
         new virtual-list vl : h=60\n\
         new table t : h=80\n\
         new tree tr : h=60\n\
         new description-list dl bordered=on\n\
         new badge bd count=3\n\
         new tag tg label=New primary sm\n\
         new avatar av name='Ada Lovelace' sm\n\
         new avatar-group ag max=2\n\
         new kbd kb key=cmd-shift-p\n\
         new progress p value=40\n\
         new progress pc variant=circle\n\
         new spinner sp sm\n\
         new skeleton sk : h=10 w=100\n\
         new shimmer sh text=Loading\n\
         new empty em title=Nothing icon=inbox\n\
         new alert al title=Hi text=There variant=success\n\
         new chart ch kind=bar x=m y=v : h=80",
    );
    h.write(&format!("{R}/l/items"), &tsv("a|Apple\nb|Banana\n"));
    h.write(&format!("{R}/vl/items"), &tsv("a|Apple\n"));
    h.write(&format!("{R}/t/columns"), &tsv("n|Name|100\n"));
    h.write(&format!("{R}/t/rows"), &tsv("1|x\n"));
    h.write(&format!("{R}/tr/items"), &tsv("a|-|A\n"));
    h.write(&format!("{R}/dl/items"), &tsv("Name|uitreefs\n"));
    h.ctl(&format!("{R}/bd"), "new icon i name=bell : size=16");
    h.ctl(&format!("{R}/ag"), "new avatar a name=Ken\nnew avatar b name=Rob\nnew avatar c name=Russ");
    h.ctl(&format!("{R}/em"), "new div act");
    h.write(&format!("{R}/ch/data"), &tsv("m|v\nJan|3\nFeb|5\n"));
    for n in [
        "l", "vl", "t", "tr", "dl", "bd", "tg", "av", "ag", "kb", "p", "pc", "sp", "sk", "sh", "em",
        "al", "ch",
    ] {
        let [_, _, w, hh] = h.bounds(&format!("{R}/{n}"));
        assert!(w > 0. && hh > 0., "{n} has no size: {w}x{hh}");
    }
    for k in ["line", "area", "pie"] {
        h.write(&format!("{R}/ch/kind"), k);
        let [_, _, w, _] = h.bounds(&format!("{R}/ch"));
        assert!(w > 0., "{k}");
    }
}

#[gpui::test]
fn data_files_validate(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new list l\nnew table t\nnew tree tr\nnew progress p\nnew tag g");
    h.write(&format!("{R}/l/items"), &tsv("# Fruit\napple|Apple|icon=apple\n-\nleek|Leek\n"));
    assert!(h.try_write(&format!("{R}/l/items"), &tsv("|Nameless\n")).is_err());
    assert_eq!(h.read(&format!("{R}/l/items")).unwrap().lines().count(), 4);
    assert!(h.try_write(&format!("{R}/t/columns"), &tsv("a|A|wide\n")).is_err());
    h.write(&format!("{R}/t/rows"), &tsv("1|a\n2|b\n3|c\n"));
    assert_eq!(h.read(&format!("{R}/t/rows")).unwrap().lines().count(), 3);
    assert!(h.try_write(&format!("{R}/t/selectable"), "column").is_err());
    assert!(h.try_write(&format!("{R}/tr/items"), "a\n").is_err());
    h.write(&format!("{R}/p/value"), "40");
    // 0.2's progress descriptor gives `value` no range, so 140 is taken.
    h.write(&format!("{R}/p/value"), "");
    // Variants are bare words on `set`, not style words (0.2).
    h.ctl(R, "set g danger outline");
    assert!(h.try_write(&format!("{R}/ctl"), "set g ghost").is_err());
    assert!(h.try_write(&format!("{R}/l/ctl"), "new text x").is_err());
    h.ctl(&format!("{R}/l"), "new div row");
}

#[gpui::test]
fn list_click_selects_and_double_click_opens(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new list l selectable=on tag=pick : h=200");
    h.write(&format!("{R}/l/items"), &tsv("a|Apple\nb|Banana\nc|Cherry\n"));
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    let [x, y, w, _] = h.bounds(&format!("{R}/l"));
    // Items are the same height; the second one is below the first.
    click_at(&mut h, x + w / 2., y + 10., 1);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "select ", &[" l win=", "value=a", " pick ", "via=user"]), "{lines:?}");
    assert_eq!(h.read(&format!("{R}/l/value")).as_deref(), Some("a"));
    click_at(&mut h, x + w / 2., y + 10., 2);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "open ", &["id=a"]), "{lines:?}");
}

#[gpui::test]
fn list_multiple_click_toggles(cx: &mut TestAppContext) {
    // A click in a `multiple` list confirms the row, which once read the
    // list while Kit was updating it (a panic).
    let mut h = window(cx);
    h.ctl(R, "new list l selectable=on multiple=on searchable=on : h=200");
    h.write(&format!("{R}/l/items"), &tsv("a|Apple\nb|Banana\nc|Cherry\n"));
    let [x, y, w, _] = h.bounds(&format!("{R}/l"));
    // Below the search input: the first row.
    let mut first = None;
    for dy in (10..120).step_by(6) {
        click_at(&mut h, x + w / 2., y + dy as f32, 1);
        if let Some(v) = h.read(&format!("{R}/l/value")).filter(|v| !v.is_empty()) {
            first = Some((dy, v));
            break;
        }
    }
    let (dy, v) = first.expect("no row took a click");
    assert_eq!(v, "a");
    click_at(&mut h, x + w / 2., y + dy as f32, 1);
    assert_eq!(h.read(&format!("{R}/l/value")).as_deref(), Some(""));
}

#[gpui::test]
fn list_value_write_selects_without_an_event(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new list l selectable=on : h=200");
    h.write(&format!("{R}/l/items"), &tsv("a|Apple\nb|Banana\n"));
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    h.write(&format!("{R}/l/value"), "b");
    let lines = h.events(&mut ev);
    assert!(!lines.iter().any(|l| l.starts_with("select")), "{lines:?}");
    let state = h.node(&format!("{R}/l"));
    let holder = state
        .host
        .states
        .borrow()
        .get(&state.node())
        .and_then(|s| s.entity.clone())
        .unwrap()
        .downcast::<super::list::ListHolder>()
        .unwrap();
    let sel = h.cx.update(|cx| {
        let s = holder.read(cx).state.read(cx);
        (s.selected_index().map(|i| i.row), s.delegate().selected.clone())
    });
    assert_eq!(sel, (Some(1), vec!["b".to_string()]));
}

#[gpui::test]
fn list_row_template_stamps_fields(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new list l selectable=on : h=200");
    h.ctl(&format!("{R}/l"), "new div row : v-flex gap=2");
    h.ctl(&format!("{R}/l/row"), "new text title text={title}\nnew text meta text='{score} by {by}'");
    h.write(&format!("{R}/l/fields"), "title\tscore\tby\n");
    h.write(&format!("{R}/l/items"), &tsv("1|Hello|10|ada\n2|World|20|ken\n"));
    // The template is stamped (so it is laid out) and never drawn as a child.
    let [_, _, w, hh] = h.bounds(&format!("{R}/l/row/title"));
    assert!(w > 0. && hh > 0.);
    let vals = std::collections::HashMap::from([("title", "Hello"), ("score", "10"), ("by", "ada")]);
    assert_eq!(super::substitute("{score} by {by} {nope}", &vals), "10 by ada {nope}");
}

#[gpui::test]
fn list_scrolled_to_end_once_per_page(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new list l : h=100");
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    let page: String = (0..3).map(|i| format!("{i}\tItem {i}\n")).collect();
    h.write(&format!("{R}/l/items"), &page);
    h.settle();
    let n = h.events(&mut ev).iter().filter(|l| l.starts_with("scrolled-to-end")).count();
    assert_eq!(n, 1);
    h.settle();
    let n = h.events(&mut ev).iter().filter(|l| l.starts_with("scrolled-to-end")).count();
    assert_eq!(n, 0, "not again for the same page");
    h.write(&format!("{R}/l/loading"), "on");
    let more: String = (0..6).map(|i| format!("{i}\tItem {i}\n")).collect();
    h.write(&format!("{R}/l/items"), &more);
    h.write(&format!("{R}/l/loading"), "off");
    h.settle();
    let n = h.events(&mut ev).iter().filter(|l| l.starts_with("scrolled-to-end")).count();
    assert_eq!(n, 1, "again for the next page");
}

fn table(h: &mut Harness) {
    h.ctl(R, "new table t stripe=on selectable=row sortable=on tag=files : h=300");
    h.write(
        &format!("{R}/t/columns"),
        &tsv("name|Name|200|sort\nsize|Size|90|sort|align=right\n"),
    );
    h.write(&format!("{R}/t/rows"), &tsv("1|b.txt|300\n2|a.txt|12\n3|c.txt|7\n"));
}

#[gpui::test]
fn table_click_selects_row_and_sorted_on_sorts(cx: &mut TestAppContext) {
    let mut h = window(cx);
    table(&mut h);
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    let [x, y, _, _] = h.bounds(&format!("{R}/t"));
    // Header, then rows of the same height: click inside the first row.
    let row_h = 32.;
    click_at(&mut h, x + 50., y + row_h * 1.5, 1);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "select ", &[" t win=", "row=1", " files "]), "{lines:?}");
    assert_eq!(h.read(&format!("{R}/t/value")).as_deref(), Some("1"));
    click_at(&mut h, x + 50., y + row_h * 1.5, 2);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "open ", &["row=1"]), "{lines:?}");

    // The client's sort, drawn by the host.
    h.write(&format!("{R}/t/sorted"), "on");
    h.write(&format!("{R}/t/sort"), "size asc");
    let order = order_of(&mut h);
    assert_eq!(order, ["3", "2", "1"]);
    h.write(&format!("{R}/t/sort"), "name desc");
    assert_eq!(order_of(&mut h), ["3", "1", "2"]);
    // Selection follows the row, not the position.
    assert_eq!(h.read(&format!("{R}/t/value")).as_deref(), Some("1"));
}

fn order_of(h: &mut Harness) -> Vec<String> {
    let n = h.node(&format!("{R}/t"));
    let e = n
        .host
        .states
        .borrow()
        .get(&n.node())
        .and_then(|s| s.entity.clone())
        .unwrap()
        .downcast::<super::table::TableHolder>()
        .unwrap();
    h.cx.update(|cx| {
        let d = e.read(cx).state.read(cx).delegate();
        d.order.iter().map(|i| d.rows[*i].id.clone()).collect()
    })
}

#[gpui::test]
fn table_header_click_sends_sort(cx: &mut TestAppContext) {
    let mut h = window(cx);
    table(&mut h);
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    // The sort button sits at the right end of the header cell.
    let [x, y, _, _] = h.bounds(&format!("{R}/t"));
    let mut lines = vec![];
    for dx in (100..240).step_by(4) {
        click_at(&mut h, x + dx as f32, y + 16., 1);
        lines = h.events(&mut ev);
        if lines.iter().any(|l| l.starts_with("sort ")) {
            break;
        }
    }
    assert!(has(&lines, "sort ", &["col=name", "dir=desc"]), "{lines:?}");
    assert_eq!(h.read(&format!("{R}/t/sort")).as_deref(), Some("name desc"));
    // The client sorts: rows stay as written.
    assert_eq!(order_of(&mut h), ["1", "2", "3"]);
}

#[gpui::test]
fn table_rows_rewrite_adds_rows(cx: &mut TestAppContext) {
    // 0.2 has no `append` file: a client rewrites `rows`.
    let mut h = window(cx);
    table(&mut h);
    h.write(&format!("{R}/t/rows"), &tsv("1|b.txt|300\n2|a.txt|12\n3|c.txt|7\n4|d.txt|9\n"));
    assert_eq!(order_of(&mut h), ["1", "2", "3", "4"]);
}

#[gpui::test]
fn tree_click_expands_and_selects(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new tree tr selectable=on : h=200");
    h.write(&format!("{R}/tr/items"), &tsv("src|-|src|icon=folder\nmain|src|main.rs\ndocs|-|docs\n"));
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    let [x, y, _, _] = h.bounds(&format!("{R}/tr"));
    click_at(&mut h, x + 40., y + 10., 1);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "expand ", &["id=src", "value=on"]), "{lines:?}");
    assert!(has(&lines, "select ", &["value=src"]), "{lines:?}");
    assert_eq!(h.read(&format!("{R}/tr/expanded")).as_deref(), Some("src"));
    assert_eq!(h.read(&format!("{R}/tr/value")).as_deref(), Some("src"));
}

#[gpui::test]
fn tree_keys_are_a_file_trees(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new tree tr selectable=on : h=300");
    h.write(&format!("{R}/tr/items"), &tsv("a|-|a|icon=folder\na1|a|a1\na2|a|a2\nb|-|b\nc|-|c\n"));
    let mut ev = h.subscribe("events");
    // Clicking the folder selects it, opens it and focuses the tree.
    let [x, y, _, _] = h.bounds(&format!("{R}/tr"));
    click_at(&mut h, x + 40., y + 10., 1);
    h.events(&mut ev);
    let sel = |h: &mut Harness| h.read(&format!("{R}/tr/value")).unwrap_or_default();
    let exp = |h: &mut Harness| h.read(&format!("{R}/tr/expanded")).unwrap_or_default();
    assert_eq!((sel(&mut h), exp(&mut h)), ("a".into(), "a".into()));
    for (key, want) in [
        ("up", "a"),    // stops at the top, no wrapping
        ("down", "a1"),
        ("left", "a"),  // from a file, the parent
        ("right", "a1"), // on an open folder, its first child
        ("end", "c"),
        ("down", "c"),  // stops at the bottom
        ("home", "a"),
        ("pagedown", "c"),
        ("pageup", "a"),
    ] {
        h.keys("main", key);
        assert_eq!(sel(&mut h), want, "after {key}");
    }
    // Left on an open folder closes it, Right on a closed one opens it,
    // and the selection stays.
    h.keys("main", "left");
    assert_eq!((sel(&mut h), exp(&mut h)), ("a".into(), "".into()));
    h.keys("main", "right");
    assert_eq!((sel(&mut h), exp(&mut h)), ("a".into(), "a".into()));
    // Enter on a folder closes it; on a file it opens.
    h.keys("main", "enter");
    assert_eq!(exp(&mut h), "");
    h.events(&mut ev);
    h.keys("main", "end");
    h.keys("main", "enter");
    let lines = h.events(&mut ev);
    assert!(has(&lines, "open ", &["id=c"]), "{lines:?}");
}

/// The tree node's Kit state: (selected row's ID, rows shown, row height).
fn kit_tree(h: &mut Harness, path: &str) -> (Option<String>, Vec<String>, f32) {
    let n = h.node(path);
    let e = n
        .host
        .states
        .borrow()
        .get(&n.node())
        .and_then(|s| s.entity.clone())
        .unwrap()
        .downcast::<super::tree::TreeHolder>()
        .unwrap();
    h.cx.update(|cx| {
        let s = e.read(cx).state.read(cx);
        let ids: Vec<String> = (0..)
            .map_while(|i| s.entry(i).map(|e| e.item().id.to_string()))
            .collect();
        let st = s.scroll_handle().0.borrow();
        let row = st
            .last_item_size
            .map_or(0., |sz| sz.contents.height.as_f32() / ids.len().max(1) as f32);
        (s.selected_item().map(|i| i.id.to_string()), ids, row)
    })
}

#[gpui::test]
fn tree_selection_survives_items_rewrite(cx: &mut TestAppContext) {
    // A lazily filled tree, as agentui's file panel: not selectable, a
    // folder holds a disabled placeholder until opening it rewrites `items`.
    let mut h = window(cx);
    let t = format!("{R}/tr");
    h.ctl(R, "new tree tr : h=300");
    h.write(
        &format!("{t}/items"),
        &tsv("/d|-|d|icon=folder\n/d/…|/d|…|disabled\n/e|-|e|icon=folder\n/e/…|/e|…|disabled\n/f|-|f\n"),
    );
    let mut ev = h.subscribe("events");
    let sel = |h: &mut Harness| kit_tree(h, &format!("{R}/tr")).0.unwrap_or_default();
    let [x, y, _, _] = h.bounds(&t);
    click_at(&mut h, x + 40., y + 10., 1);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "expand ", &["id=/d", "value=on"]), "{lines:?}");
    assert!(!lines.iter().any(|l| l.starts_with("select ")), "{lines:?}");
    assert_eq!(sel(&mut h), "/d");
    // While it loads: Right stays (the placeholder isn't a row to go to),
    // Down skips the placeholder, Up comes back.
    for (key, want) in [("right", "/d"), ("down", "/e"), ("up", "/d")] {
        h.keys("main", key);
        assert_eq!(sel(&mut h), want, "after {key}");
    }
    // The expand handler lists it: the placeholder's line goes, the
    // entries come at the end. The selection stays, and keys go on from it.
    h.write(
        &format!("{t}/items"),
        &tsv("/d|-|d|icon=folder\n/e|-|e|icon=folder\n/e/…|/e|…|disabled\n/f|-|f\n/d/x|/d|x\n/d/y|/d|y\n"),
    );
    assert_eq!(sel(&mut h), "/d");
    assert_eq!(h.read(&format!("{t}/expanded")).as_deref(), Some("/d"));
    h.keys("main", "down");
    assert_eq!(sel(&mut h), "/d/x");
    h.keys("main", "down");
    assert_eq!(sel(&mut h), "/d/y");
    // A rewrite without the selected item selects its parent.
    h.write(
        &format!("{t}/items"),
        &tsv("/d|-|d|icon=folder\n/e|-|e|icon=folder\n/e/…|/e|…|disabled\n/f|-|f\n/d/x|/d|x\n"),
    );
    assert_eq!(sel(&mut h), "/d");
    // Collapsing through `expanded` moves a hidden selection to its folder.
    h.keys("main", "down");
    assert_eq!(sel(&mut h), "/d/x");
    h.write(&format!("{t}/expanded"), "/e");
    assert_eq!(sel(&mut h), "/d");
    assert_eq!(kit_tree(&mut h, &t).1, ["/d", "/e", "/e/…", "/f"]);
    assert_eq!(h.read(&format!("{t}/value")).as_deref().unwrap_or(""), "");
}

#[gpui::test]
fn tree_selectable_rewrite_keeps_selection_quietly(cx: &mut TestAppContext) {
    let mut h = window(cx);
    let t = format!("{R}/tr");
    h.ctl(R, "new tree tr selectable=on : h=300");
    h.write(&format!("{t}/items"), &tsv("a|-|a\nb|-|b\nc|-|c\n"));
    let mut ev = h.subscribe("events");
    let [x, y, _, _] = h.bounds(&t);
    click_at(&mut h, x + 40., y + 10., 1);
    h.keys("main", "down");
    assert_eq!(h.read(&format!("{t}/value")).as_deref(), Some("b"));
    h.events(&mut ev);
    // A new row above: the selection follows its item, without an event.
    h.write(&format!("{t}/items"), &tsv("0|-|0\na|-|a\nb|-|b\nc|-|c\n"));
    assert_eq!(kit_tree(&mut h, &t).0.as_deref(), Some("b"));
    let lines = h.events(&mut ev);
    assert!(!lines.iter().any(|l| l.starts_with("select ")), "{lines:?}");
    // Its item gone: the row in its place, mirrored.
    h.write(&format!("{t}/items"), &tsv("0|-|0\na|-|a\nc|-|c\n"));
    assert_eq!(kit_tree(&mut h, &t).0.as_deref(), Some("c"));
    assert_eq!(h.read(&format!("{t}/value")).as_deref(), Some("c"));
    // A client's write of `value` moves it.
    h.write(&format!("{t}/value"), "a");
    assert_eq!(kit_tree(&mut h, &t).0.as_deref(), Some("a"));
    h.keys("main", "down");
    assert_eq!(h.read(&format!("{t}/value")).as_deref(), Some("c"));
}

#[gpui::test]
fn tree_clicks_are_a_file_trees(cx: &mut TestAppContext) {
    let mut h = window(cx);
    let t = format!("{R}/tr");
    h.ctl(R, "new tree tr : h=300");
    h.write(&format!("{t}/items"), &tsv("a|-|a\na1|a|a1\nb|-|b\nc|-|c\n"));
    let mut ev = h.subscribe("events");
    let [x, y, _, _] = h.bounds(&t);
    click_at(&mut h, x + 40., y + 10., 1);
    let (_, _, row) = kit_tree(&mut h, &t);
    assert!(row > 10., "row height {row}");
    let at = |i: usize| y + row * i as f32 + row / 2.;
    assert_eq!(h.read(&format!("{t}/expanded")).as_deref(), Some("a"));
    h.events(&mut ev);
    // A double-click on a folder toggles it once and opens nothing.
    click_at(&mut h, x + 40., at(0), 2);
    assert_eq!(h.read(&format!("{t}/expanded")).as_deref(), Some(""));
    let lines = h.events(&mut ev);
    assert_eq!(
        lines.iter().filter(|l| l.starts_with("expand ")).count(),
        1,
        "{lines:?}"
    );
    assert!(!lines.iter().any(|l| l.starts_with("open ")), "{lines:?}");
    // A click on a file selects it, and keys go on from there.
    click_at(&mut h, x + 40., at(1), 1);
    assert_eq!(kit_tree(&mut h, &t).0.as_deref(), Some("b"));
    h.keys("main", "down");
    assert_eq!(kit_tree(&mut h, &t).0.as_deref(), Some("c"));
    // A double-click on a file opens it.
    h.events(&mut ev);
    click_at(&mut h, x + 40., at(1), 2);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "open ", &["id=b"]), "{lines:?}");
}

#[gpui::test]
fn tree_page_keys_move_a_page_and_letters_select(cx: &mut TestAppContext) {
    let mut h = window(cx);
    let t = format!("{R}/tr");
    h.ctl(R, "new tree tr : h=200");
    let names = ["alpha", "apple", "beta", "berry", "bin", "cat"];
    let items: String = (0..40)
        .map(|i| format!("r{i}\t-\t{}{i}\n", names[i % names.len()]))
        .collect();
    h.write(&format!("{t}/items"), &items);
    let [x, y, _, _] = h.bounds(&t);
    click_at(&mut h, x + 40., y + 10., 1);
    let (_, _, row) = kit_tree(&mut h, &t);
    let page = (200. / row).floor() as usize - 1;
    assert!((2..10).contains(&page), "page {page}");
    let sel = |h: &mut Harness| kit_tree(h, &format!("{R}/tr")).0.unwrap_or_default();
    h.keys("main", "pagedown");
    assert_eq!(sel(&mut h), format!("r{page}"));
    h.keys("main", "pagedown");
    assert_eq!(sel(&mut h), format!("r{}", 2 * page));
    h.keys("main", "pageup");
    assert_eq!(sel(&mut h), format!("r{page}"));
    h.keys("main", "home");
    // Letters: the next row starting with them; the same letter steps on;
    // more letters narrow it.
    h.keys("main", "b");
    assert_eq!(sel(&mut h), "r2"); // beta2
    h.keys("main", "b");
    assert_eq!(sel(&mut h), "r3"); // berry3
    h.advance(std::time::Duration::from_secs(2));
    h.keys("main", "c");
    assert_eq!(sel(&mut h), "r5"); // cat5
    h.advance(std::time::Duration::from_secs(2));
    h.keys("main", "b i");
    assert_eq!(sel(&mut h), "r10"); // bin10, after cat5
}

#[gpui::test]
fn tree_expanded_file_expands(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new tree tr : h=200");
    h.write(&format!("{R}/tr/items"), &tsv("src|-|src\nmain|src|main.rs\ndocs|-|docs\n"));
    let n = h.node(&format!("{R}/tr"));
    let count = |h: &mut Harness| {
        let e = n
            .host
            .states
            .borrow()
            .get(&n.node())
            .and_then(|s| s.entity.clone())
            .unwrap()
            .downcast::<super::tree::TreeHolder>()
            .unwrap();
        h.cx.update(|cx| {
            let s = e.read(cx).state.read(cx);
            (0..10).take_while(|i| s.entry(*i).is_some()).count()
        })
    };
    assert_eq!(count(&mut h), 2);
    h.write(&format!("{R}/tr/expanded"), "src");
    assert_eq!(count(&mut h), 3);
}

/// The tree's folder under a drag, as it highlights it.
fn tree_drop_row(h: &mut Harness, path: &str) -> Option<String> {
    let n = h.node(path);
    let e = n
        .host
        .states
        .borrow()
        .get(&n.node())
        .and_then(|s| s.entity.clone())
        .unwrap()
        .downcast::<super::tree::TreeHolder>()
        .unwrap();
    h.cx.update(|cx| e.read(cx).meta.borrow().drop_row.clone())
}

#[gpui::test]
fn tree_drop_says_which_folder(cx: &mut TestAppContext) {
    let dir = std::env::temp_dir().join(format!("uitree-tree-drop-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let file = dir.join("notes.txt");
    std::fs::write(&file, "hi\n").unwrap();

    let mut h = window(cx);
    let t = format!("{R}/tr");
    h.ctl(R, "new tree tr : h=300");
    h.write(&format!("{t}/drop"), "file");
    h.write(&format!("{t}/items"), &tsv("/s|-|s|icon=folder\n/s/a.rs|/s|a.rs\n/s/d|/s|d|icon=folder\n/s/d/…|/s/d|…|disabled\ntop.txt|-|top.txt\n"));
    h.write(&format!("{t}/expanded"), "/s /s/d");
    let mut ev = h.subscribe("events");
    let [x, y, _, _] = h.bounds(&t);
    let (_, rows, row) = kit_tree(&mut h, &t);
    assert_eq!(rows, ["/s", "/s/a.rs", "/s/d", "/s/d/…", "top.txt"]);
    let at = |i: usize| point(px(x + 60.), px(y + row * i as f32 + row / 2.));
    let drop = |h: &mut Harness, ev: &mut crate::testing::Subscription, i: usize| -> (Option<String>, String) {
        let mut v = h.visual("main");
        let paths = gpui::ExternalPaths(vec![file.clone()].into());
        v.simulate_event(gpui::FileDropEvent::Entered { position: at(i), paths });
        v.simulate_event(gpui::FileDropEvent::Pending { position: at(i) });
        h.settle();
        let over = tree_drop_row(h, &t);
        let mut v = h.visual("main");
        v.simulate_event(gpui::FileDropEvent::Submit { position: at(i) });
        h.settle();
        let lines = h.events(ev);
        let d = lines.iter().find(|l| l.starts_with("drop - tr ")).unwrap_or_else(|| panic!("{lines:?}")).clone();
        let seq = d.split_whitespace().find_map(|w| w.strip_prefix("seq=")).unwrap().to_string();
        h.write(&format!("{t}/ctl"), &format!("refuse seq={seq}"));
        (over, d)
    };
    h.events(&mut ev);
    // A folder row: that folder.
    let (over, d) = drop(&mut h, &mut ev, 0);
    assert_eq!(over.as_deref(), Some("/s"));
    assert!(d.contains(" types=file") && d.contains(" item=/s "), "{d}");
    // A file row: its parent folder.
    let (over, d) = drop(&mut h, &mut ev, 1);
    assert_eq!(over.as_deref(), Some("/s"));
    assert!(d.contains(" item=/s "), "{d}");
    // A nested folder, and its placeholder row: the nested folder.
    let (_, d) = drop(&mut h, &mut ev, 2);
    assert!(d.contains(" item=/s/d"), "{d}");
    let (over, d) = drop(&mut h, &mut ev, 3);
    assert_eq!(over.as_deref(), Some("/s/d"));
    assert!(d.contains(" item=/s/d"), "{d}");
    // A top-level file, and the empty space below the rows: no item.
    let (over, d) = drop(&mut h, &mut ev, 4);
    assert_eq!(over, None);
    assert!(!d.contains(" item="), "{d}");
    let (_, d) = drop(&mut h, &mut ev, 8);
    assert!(!d.contains(" item="), "{d}");
    // The host path never reaches the client.
    assert!(!d.contains("notes.txt"), "{d}");
    let _ = std::fs::remove_dir_all(&dir);
}

#[gpui::test]
fn tag_and_alert_close(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(
        R,
        "new tag g label=Closable closable=on danger\n\
         new alert a title=Oops text=Bad variant=error closable=on",
    );
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    // The tag's close icon is at its right end.
    let [x, y, w, hh] = h.bounds(&format!("{R}/g"));
    let mut lines = vec![];
    for dx in 1..(w as i32) {
        click_at(&mut h, x + w - dx as f32, y + hh / 2., 1);
        lines = h.events(&mut ev);
        if lines.iter().any(|l| l.starts_with("close ")) {
            break;
        }
    }
    assert!(has(&lines, "close ", &[" g win="]), "{lines:?}");
    // The alert's close button is at its top right.
    let [x, y, w, _] = h.bounds(&format!("{R}/a"));
    let before = h.bounds(&format!("{R}/a"));
    for dx in [12., 16., 20., 24., 28.] {
        click_at(&mut h, x + w - dx, y + 16., 1);
        if h.events(&mut ev).iter().any(|l| l.starts_with("close ") && l.contains(" a win=")) {
            // Hidden now; a write shows it again.
            h.write(&format!("{R}/a/text"), "Again");
            assert_eq!(h.bounds(&format!("{R}/a"))[3], before[3]);
            return;
        }
    }
    panic!("no alert close");
}

#[gpui::test]
fn chart_click_selects_band(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.ctl(R, "new chart c kind=bar x=m y=v : h=100 w=200");
    h.write(&format!("{R}/c/data"), &tsv("m|v\nJan|3\nFeb|5\n"));
    let mut ev = h.subscribe("events");
    h.events(&mut ev);
    let [x, y, w, _] = h.bounds(&format!("{R}/c"));
    click_at(&mut h, x + w * 0.75, y + 50., 1);
    let lines = h.events(&mut ev);
    assert!(has(&lines, "select ", &["x=Feb"]), "{lines:?}");
    assert_eq!(
        super::chart::points("m\tv\nJan\t3\nx\tnope\nFeb\t1,000\n", "m", "v"),
        vec![("Jan".to_string(), 3.), ("Feb".to_string(), 1000.)]
    );
}

#[gpui::test]
fn tree_document_with_data_types(cx: &mut TestAppContext) {
    let mut h = window(cx);
    h.write(
        &format!("{R}/tree"),
        "div root : v-flex size-full\n\
         \x20 badge b  count=120  max=99\n\
         \x20   icon i  name=inbox : size=20\n\
         \x20 avatar-group g  max=3\n\
         \x20   avatar a  name='Ken Thompson'\n\
         \x20 progress p  value=72  variant=circle\n",
    );
    let [_, _, w, _] = h.bounds(&format!("{R}/b/i"));
    assert!(w > 0.);
}

/// The gallery example's data stories (examples/rc/gallery), written as
/// gallery.rc does: the story's `tree` document into the story node, then
/// its files at the same relative paths, as written (Plan 9 words).
#[gpui::test]
fn gallery_data_stories_render(cx: &mut TestAppContext) {
    macro_rules! g {
        ($p:literal) => {
            include_str!(concat!(env!("CARGO_MANIFEST_DIR"), "/fixtures/gallery/", $p))
        };
    }
    type Files = &'static [(&'static str, &'static str)];
    let stories: &[(&str, &str, Files)] = &[
        ("badge", g!("badge/tree"), &[]),
        ("progress", g!("progress/tree"), &[]),
        ("avatar", g!("avatar/tree"), &[]),
        ("kbd", g!("kbd/tree"), &[]),
        (
            "chart",
            g!("chart/tree"),
            &[
                ("v/line/data", g!("chart/v/line/data")),
                ("v/bar/data", g!("chart/v/bar/data")),
                ("v/area/data", g!("chart/v/area/data")),
                ("v/pie/data", g!("chart/v/pie/data")),
            ],
        ),
        (
            "table",
            g!("table/tree"),
            &[
                ("t/columns", g!("table/t/columns")),
                ("t/rows", g!("table/t/rows")),
            ],
        ),
        (
            "tree",
            g!("treeview/tree"),
            &[
                ("t/items", g!("treeview/t/items")),
                ("t/expanded", g!("treeview/t/expanded")),
            ],
        ),
    ];
    let mut h = window(cx);
    h.ctl(R, "new scroll story : flex-1 overflow-y-scroll p=24");
    let s = format!("{R}/story");
    for (name, doc, files) in stories {
        if let Err(e) = h.try_write(&format!("{s}/tree"), doc) {
            panic!("{name}/tree: {e}");
        }
        for (f, body) in files.iter() {
            if let Err(e) = h.try_write(&format!("{s}/{f}"), body) {
                panic!("{name}/{f}: {e}");
            }
        }
        let [_, _, w, hh] = h.bounds(&s);
        assert!(w > 0. && hh > 0., "{name}");
    }
}
