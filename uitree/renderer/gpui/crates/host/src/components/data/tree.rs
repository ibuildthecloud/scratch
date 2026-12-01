//! `tree`: GPUI Kit's `TreeState`, built from `items` lines (`id parent
//! label [icon=] [disabled]`, parent `-` for roots) and the `expanded` IDs.
//! The user's expanding and collapsing goes out as `expand id= value=on|off`
//! and is mirrored to `expanded`; selection as `select value=` and `value`.
//!
//! It behaves like the usual file tree (VS Code's explorer, a Finder list),
//! not like GPUI Kit's own (which wraps around at the ends, skips the first
//! row from no selection, scrolls a visible row to an edge, and has Left and
//! Right only expand and collapse). The
//! node takes the keys first (capture phase), so Kit's handlers run only to
//! expand or collapse, which its API doesn't offer from outside:
//!
//! - Up, Down: the row above or below, stopping at the ends; from no
//!   selection, the first row. The view scrolls only as far as needed.
//! - Right: expands a closed folder; on an open one, its first child.
//! - Left: collapses an open folder; otherwise, the parent.
//! - Home, End, Page Up, Page Down: the first, the last, a page (the rows
//!   that fit, less one) up or down.
//! - Enter: expands or collapses a folder; on anything else, `open id=`,
//!   as a double-click does.
//! - Typing letters selects the next row whose label starts with them
//!   (typed within a second of each other; the same letter again cycles).
//!
//! A click selects the row, focuses the tree (keys go on from there) and
//! toggles a folder; the second click of a double-click doesn't toggle it
//! back. Disabled rows (e.g. a lazily filled folder's `…` placeholder) are
//! muted, can't be clicked, and keys skip them.
//!
//! **Drops.** A tree that is a drop target (its `drop` file, transfer.md)
//! says which row a drop lands in: while a drag is over the tree, the
//! folder under the pointer, or the parent folder of a file under it, is
//! highlighted with the rows inside it, and the drop carries `item=ID` of
//! that folder. Over no row, or a top-level file, the drop has no `item=`.
//!
//! The selected row is highlighted whether or not the tree is `selectable`
//! (that only decides whether it's mirrored to `value`). It survives a
//! rewrite of `items` (a lazily filled folder rewrites them when it opens):
//! the same ID is selected again, or, if it's gone, its nearest ancestor
//! still shown. Only a client's write of `value` moves it.

use std::cell::RefCell;
use std::collections::{HashMap, HashSet, VecDeque};
use std::rc::Rc;
use std::time::{Duration, Instant};

use gpui::{
    AnyElement, AnyEntity, App, AppContext as _, ClickEvent, DragMoveEvent, Entity, ExternalPaths, InteractiveElement as _,
    IntoElement, KeyBinding, KeyDownEvent, MouseButton, ParentElement, ScrollStrategy, SharedString, Styled, Subscription,
    Window, actions, px,
};
use gpui_kit::base::actions::{Confirm, SelectDown, SelectLeft, SelectRight, SelectUp};
use gpui_component::{
    IconName, h_flex,
    list::ListItem,
    tree::{TreeEvent, TreeItem as KitItem, TreeState, tree},
};
use crate::data_lines::TreeItem;

use super::{Watch, icon, id_set, lines, no_verbs, spec};
use crate::{Component, ComponentRegistry, NodeView, RenderCx};

pub fn register(reg: &mut ComponentRegistry) {
    reg.add(TreeComp);
}

/// GPUI Kit's tree's key context; its arrows are bound there.
const KEY_CONTEXT: &str = "Tree";
/// Rows a Page Up or Page Down moves before the tree has been laid out.
const PAGE: usize = 10;
/// How long typed letters add up to one prefix.
const TYPE_AHEAD: Duration = Duration::from_millis(1000);

actions!(uitree_tree, [First, Last, PageUp, PageDown]);

fn ensure_key_bindings(cx: &mut App) {
    struct Bound;
    impl gpui::Global for Bound {}
    if cx.has_global::<Bound>() {
        return;
    }
    cx.set_global(Bound);
    cx.bind_keys([
        KeyBinding::new("home", First, Some(KEY_CONTEXT)),
        KeyBinding::new("end", Last, Some(KEY_CONTEXT)),
        KeyBinding::new("pageup", PageUp, Some(KEY_CONTEXT)),
        KeyBinding::new("pagedown", PageDown, Some(KEY_CONTEXT)),
        KeyBinding::new("enter", Confirm { secondary: false }, Some(KEY_CONTEXT)),
    ]);
}

/// The rows shown, which TreeState doesn't count for us.
fn rows(s: &TreeState) -> usize {
    let mut n = 0;
    while s.entry(n).is_some() {
        n += 1;
    }
    n
}

/// Whether row `ix` can be selected: shown and not disabled.
fn enabled(s: &TreeState, ix: usize) -> bool {
    s.entry(ix).is_some_and(|e| !e.is_disabled())
}

/// The rows a Page Up or Page Down moves: as many as the view shows, less
/// one, so the row moved from stays in sight.
fn page(s: &TreeState) -> usize {
    // A uniform list's last layout: `item` is its view, `contents` all rows.
    let n = rows(s);
    let st = s.scroll_handle().0.borrow();
    match st.last_item_size {
        Some(sz) if n > 0 && sz.contents.height.as_f32() > 0. => {
            let row = sz.contents.height.as_f32() / n as f32;
            ((sz.item.height.as_f32() / row).floor() as usize).saturating_sub(1).max(1)
        }
        _ => PAGE,
    }
}

/// Selects row `ix` and scrolls only as far as it takes to show it.
fn go(state: &Entity<TreeState>, ix: usize, cx: &mut App) {
    state.update(cx, |s, cx| {
        s.set_selected_index(Some(ix), cx);
        s.scroll_to_item(ix, ScrollStrategy::Nearest);
        cx.notify();
    });
}

/// Where a navigation key goes from the selection: Some(row), or None to
/// leave the key to GPUI Kit (Left and Right on a folder that expands or
/// collapses). Disabled rows are skipped.
fn target(s: &TreeState, key: Key) -> Option<usize> {
    let n = rows(s);
    let first = (0..n).find(|i| enabled(s, *i));
    let Some(ix) = s.selected_index().filter(|ix| *ix < n) else {
        return first;
    };
    let e = s.entry(ix)?;
    let last = (0..n).rev().find(|i| enabled(s, *i));
    Some(match key {
        Key::Up => (0..ix).rev().find(|i| enabled(s, *i)).unwrap_or(ix),
        Key::Down => (ix + 1..n).find(|i| enabled(s, *i)).unwrap_or(ix),
        Key::First => first.unwrap_or(ix),
        Key::Last => last.unwrap_or(ix),
        // A page away, or the nearest row short of that.
        Key::PageUp => (ix.saturating_sub(page(s))..ix)
            .find(|i| enabled(s, *i))
            .unwrap_or(ix),
        Key::PageDown => (ix + 1..=(ix + page(s)).min(n - 1))
            .rev()
            .find(|i| enabled(s, *i))
            .unwrap_or(ix),
        Key::Right if e.is_folder() && !e.is_expanded() => return None,
        // An open folder's first child, unless that's still a placeholder.
        Key::Right => match s.entry(ix + 1) {
            Some(c) if e.is_folder() && c.depth() > e.depth() && !c.is_disabled() => ix + 1,
            _ => ix,
        },
        Key::Left if e.is_folder() && e.is_expanded() => return None,
        Key::Left => (0..ix)
            .rev()
            .find(|i| s.entry(*i).is_some_and(|p| p.depth() < e.depth()))
            .unwrap_or(ix),
    })
}

#[derive(Clone, Copy)]
enum Key {
    Up,
    Down,
    Left,
    Right,
    First,
    Last,
    PageUp,
    PageDown,
}

/// Handles a navigation key for the tree in `state`; a key it leaves to
/// GPUI Kit propagates to Kit's handler.
fn nav(state: &Entity<TreeState>, key: Key, cx: &mut App) {
    if let Some(ix) = target(state.read(cx), key) {
        go(state, ix, cx);
        cx.stop_propagation();
    }
}

/// Type-to-select: the typed prefix so far.
#[derive(Default)]
struct Typed {
    text: String,
    at: Option<Instant>,
}

/// A typed letter: selects the next row whose label starts with the
/// letters typed so far. Returns whether it was taken.
fn type_ahead(state: &Entity<TreeState>, meta: &RefCell<Meta>, ch: &str, cx: &mut App) -> bool {
    // The executor's clock, which tests can move.
    let now = cx.background_executor().now();
    let mut m = meta.borrow_mut();
    let t = &mut m.typed;
    if t.at.is_none_or(|at| now.duration_since(at) > TYPE_AHEAD) {
        t.text.clear();
    }
    // A space only adds to a prefix ("my file"); alone it's not a search.
    if t.text.is_empty() && ch.trim().is_empty() {
        return false;
    }
    t.at = Some(now);
    t.text.push_str(&ch.to_lowercase());
    let text = t.text.clone();
    drop(m);
    let s = state.read(cx);
    let n = rows(s);
    if n == 0 {
        return true;
    }
    // The same letter again (or the first) steps to the next match; more
    // letters refine the current one, which may still match.
    let mut chars = text.chars();
    let c0 = chars.next().unwrap_or_default();
    let (prefix, step) = if chars.all(|c| c == c0) {
        (c0.to_string(), 1)
    } else {
        (text, 0)
    };
    let from = s.selected_index().map_or(0, |ix| ix + step);
    let hit = (0..n).map(|k| (from + k) % n).find(|i| {
        enabled(s, *i)
            && s.entry(*i)
                .is_some_and(|e| e.item().label.to_lowercase().starts_with(&prefix))
    });
    if let Some(ix) = hit {
        go(state, ix, cx);
    }
    true
}

#[derive(Default)]
pub(crate) struct Meta {
    icons: HashMap<String, String>,
    pub(crate) expanded: Vec<String>,
    /// The selection as mirrored to `value`.
    pub(crate) value: Vec<String>,
    selectable: bool,
    multiple: bool,
    /// The Kit selection last seen, to notice the user's clicks.
    last_kit: Option<SharedString>,
    /// Each item's parent, from `items`, to find where a selection whose
    /// row is gone goes.
    parents: HashMap<String, String>,
    /// `expanded` and `value` as this node mirrored them, oldest first,
    /// until the files read so: a file that changes to one of them is the
    /// echo of the user's doing, not a client's write, even when it comes
    /// after the user changed it again.
    sent_expanded: VecDeque<Vec<String>>,
    sent_value: VecDeque<Vec<String>>,
    typed: Typed,
    /// The folder a drop would land in, while a drag is over the tree.
    pub(crate) drop_row: Option<String>,
    w_items: Watch,
    w_expanded: Watch,
    w_value: Watch,
}

pub(crate) struct TreeHolder {
    pub(crate) state: Entity<TreeState>,
    pub(crate) meta: Rc<RefCell<Meta>>,
    _subs: Vec<Subscription>,
}

/// Builds Kit items from lines; unknown parents make an item a root.
fn build(items: &[TreeItem], expanded: &HashSet<&str>) -> Vec<KitItem> {
    let ids: HashSet<&str> = items.iter().map(|i| i.id.as_str()).collect();
    let mut kids: HashMap<&str, Vec<&TreeItem>> = HashMap::new();
    let mut roots = vec![];
    for it in items {
        match it.parent.as_deref().filter(|p| ids.contains(p) && *p != it.id) {
            Some(p) => kids.entry(p).or_default().push(it),
            None => roots.push(it),
        }
    }
    fn make(
        it: &TreeItem,
        kids: &HashMap<&str, Vec<&TreeItem>>,
        exp: &HashSet<&str>,
        depth: usize,
    ) -> KitItem {
        let mut k = KitItem::new(it.id.clone(), it.label.clone())
            .expanded(exp.contains(it.id.as_str()))
            .disabled(it.disabled);
        if depth < 64
            && let Some(cs) = kids.get(it.id.as_str())
        {
            k = k.children(cs.iter().map(|c| make(c, kids, exp, depth + 1)));
        }
        k
    }
    roots.iter().map(|r| make(r, &kids, expanded, 0)).collect()
}

/// Whether `id` is `folder` or inside it, by the items' parents.
fn within(parents: &HashMap<String, String>, id: &str, folder: &str) -> bool {
    let mut cur = id;
    for _ in 0..64 {
        if cur == folder {
            return true;
        }
        match parents.get(cur) {
            Some(p) => cur = p,
            None => return false,
        }
    }
    false
}

/// A drag moving over a row: notes where a drop there lands.
fn drop_over<T: 'static>(
    meta: Rc<RefCell<Meta>>,
    target: crate::Node,
    land: Option<String>,
) -> impl Fn(&DragMoveEvent<T>, &mut Window, &mut App) + 'static {
    move |ev, _, _| {
        if ev.bounds.contains(&ev.event.position) {
            meta.borrow_mut().drop_row = land.clone();
            crate::dnd::set_drop_item(target, land.clone());
        }
    }
}

/// A drag moving anywhere: forgets the row, which `drop_over` notes again
/// if the pointer is on one (the tree's listener runs before its rows').
fn drop_clear<T: 'static>(
    meta: Rc<RefCell<Meta>>,
    target: crate::Node,
) -> impl Fn(&DragMoveEvent<T>, &mut Window, &mut App) + 'static {
    move |_, _, _| {
        meta.borrow_mut().drop_row = None;
        crate::dnd::set_drop_item(target, None);
    }
}

/// Notes a file's value as mirrored, to know its echo.
fn ours(sent: &mut VecDeque<Vec<String>>, v: Vec<String>) {
    if sent.len() >= 32 {
        sent.pop_front();
    }
    sent.push_back(v);
}

/// Whether `v`, a file's new value, is the echo of one mirrored (dropping
/// it and those before it).
fn echo(sent: &mut VecDeque<Vec<String>>, v: &[String]) -> bool {
    match sent.iter().position(|s| s == v) {
        Some(i) => {
            sent.drain(..=i);
            true
        }
        None => false,
    }
}

fn select(meta: &Rc<RefCell<Meta>>, node: &NodeView, ids: Vec<String>) {
    let mut m = meta.borrow_mut();
    if m.value == ids {
        return;
    }
    m.value = ids;
    let sent = m.value.clone();
    ours(&mut m.sent_value, sent);
    let v = m.value.join(" ");
    drop(m);
    let em = node.emitter();
    em.mirror("value", v.clone().into_bytes());
    em.event("select", &[("value", &v)]);
}

struct TreeComp;

impl Component for TreeComp {
    fn spec(&self) -> &'static crate::Spec {
        spec("tree")
    }

    fn create(&self, node: &NodeView, _: &mut Window, cx: &mut App) -> Option<AnyEntity> {
        ensure_key_bindings(cx);
        let state = cx.new(|cx| TreeState::new(cx));
        let meta = Rc::new(RefCell::new(Meta::default()));
        let (m1, n1) = (meta.clone(), node.clone());
        let expand = cx.subscribe(&state, move |_, ev: &TreeEvent, _| {
            let (id, on) = match ev {
                TreeEvent::Expanded(id) => (id.to_string(), true),
                TreeEvent::Collapsed(id) => (id.to_string(), false),
            };
            let mut m = m1.borrow_mut();
            m.expanded.retain(|x| *x != id);
            if on {
                m.expanded.push(id.clone());
            }
            let file = m.expanded.join(" ");
            let e = m.expanded.clone();
            ours(&mut m.sent_expanded, e);
            drop(m);
            let em = n1.emitter();
            em.mirror("expanded", file.into_bytes());
            em.event("expand", &[("id", &id), ("value", if on { "on" } else { "off" })]);
        });
        let (m2, n2) = (meta.clone(), node.clone());
        let observe = cx.observe(&state, move |state, cx| {
            let id = state.read(cx).selected_item().map(|i| i.id.clone());
            let mut m = m2.borrow_mut();
            if id == m.last_kit {
                return;
            }
            m.last_kit = id.clone();
            let (selectable, multiple) = (m.selectable, m.multiple);
            let mut ids = m.value.clone();
            drop(m);
            let Some(id) = id.filter(|_| selectable) else {
                return;
            };
            let id = id.to_string();
            if multiple {
                if let Some(p) = ids.iter().position(|x| *x == id) {
                    ids.remove(p);
                } else {
                    ids.push(id);
                }
            } else {
                ids = vec![id];
            }
            select(&m2, &n2, ids);
        });
        let h = TreeHolder {
            state,
            meta,
            _subs: vec![expand, observe],
        };
        Some(cx.new(|_| h).into())
    }

    fn verb(
        &self,
        _: &NodeView,
        _: Option<&AnyEntity>,
        cmd: &crate::Ctl,
        _: &mut Window,
        _: &mut App,
    ) -> crate::VerbResult {
        no_verbs(cmd)
    }

    fn render(&self, rcx: &mut RenderCx, node: &NodeView) -> AnyElement {
        let Some(holder) = rcx.state::<TreeHolder>(node) else {
            return rcx.element(node).into_any_element();
        };
        let (state, meta) = {
            let h = holder.read(rcx.cx_ref());
            (h.state.clone(), h.meta.clone())
        };
        sync(&state, &meta, node, rcx.cx());
        let (m, em) = (meta.clone(), node.emitter());
        let (droppable, target) = (crate::dnd::is_target(node), node.node());
        let drop_bg = rcx.token("primary").map(|c| c.opacity(0.18));
        let view = tree(&state, move |ix, entry, _selected, _, cx| {
            let item = entry.item();
            let meta = m.clone();
            let m = m.borrow();
            let id = item.id.to_string();
            // Where a drop on this row lands: a folder, or a file's parent.
            let land = if entry.is_folder() { Some(id.clone()) } else { m.parents.get(&id).cloned() };
            let lit = droppable
                && cx.has_active_drag()
                && m.drop_row.as_deref().is_some_and(|f| within(&m.parents, &id, f));
            let mut row = h_flex()
                .gap_1()
                .items_center()
                .pl(px(16. * entry.depth() as f32));
            row = row.child(if entry.is_folder() {
                gpui_component::Icon::new(if entry.is_expanded() {
                    IconName::ChevronDown
                } else {
                    IconName::ChevronRight
                })
                .into_any_element()
            } else {
                gpui::div().w(px(16.)).into_any_element()
            });
            if let Some(i) = m.icons.get(&id) {
                row = row.child(icon(i));
            }
            row = row.child(item.label.clone());
            let em = em.clone();
            let (open_id, folder) = (id.clone(), entry.is_folder());
            let mut li = ListItem::new(("tree-item", ix));
            if droppable {
                li = li
                    .on_drag_move::<ExternalPaths>(drop_over(meta.clone(), target, land.clone()))
                    .on_drag_move::<crate::dnd::DragValue>(drop_over(meta, target, land));
                // Over the row, so a selected row (Kit's background, set
                // after this) shows it too.
                if lit && let Some(bg) = drop_bg {
                    li = li.suffix(move |_, _| gpui::div().absolute().inset_0().bg(bg).into_any_element());
                }
            }
            li
                .confirmed(m.multiple && m.value.contains(&id))
                .child(row)
                // Kit outlines a right-clicked row until the rows next
                // change, for a context menu the node doesn't have.
                .on_mouse_down(MouseButton::Right, |_, _, cx| cx.stop_propagation())
                // Runs before Kit's click on the row, which selects it and
                // toggles a folder.
                .on_click(move |ev: &ClickEvent, _, cx| {
                    if ev.click_count() < 2 {
                        return;
                    }
                    if folder {
                        // The first click toggled it; the second doesn't
                        // toggle it back.
                        cx.stop_propagation();
                    } else {
                        em.event("open", &[("id", &open_id)]);
                    }
                })
        });
        let keys = |k: Key| {
            let st = state.clone();
            move |_: &dyn std::any::Any, _: &mut Window, cx: &mut App| nav(&st, k, cx)
        };
        let (st, em) = (state.clone(), node.emitter());
        let (st2, m2) = (state.clone(), meta.clone());
        let (k_up, k_down, k_left, k_right) = (keys(Key::Up), keys(Key::Down), keys(Key::Left), keys(Key::Right));
        let (k_first, k_last, k_pgup, k_pgdn) = (keys(Key::First), keys(Key::Last), keys(Key::PageUp), keys(Key::PageDown));
        let mut el = rcx.element(node);
        if droppable {
            el = el
                .on_drag_move::<ExternalPaths>(drop_clear(meta.clone(), target))
                .on_drag_move::<crate::dnd::DragValue>(drop_clear(meta.clone(), target));
        }
        el
            .flex()
            .flex_col()
            .capture_action(move |a: &SelectUp, w, cx| k_up(a, w, cx))
            .capture_action(move |a: &SelectDown, w, cx| k_down(a, w, cx))
            .capture_action(move |a: &SelectLeft, w, cx| k_left(a, w, cx))
            .capture_action(move |a: &SelectRight, w, cx| k_right(a, w, cx))
            .capture_action(move |a: &First, w, cx| k_first(a, w, cx))
            .capture_action(move |a: &Last, w, cx| k_last(a, w, cx))
            .capture_action(move |a: &PageUp, w, cx| k_pgup(a, w, cx))
            .capture_action(move |a: &PageDown, w, cx| k_pgdn(a, w, cx))
            // Enter: a folder is Kit's (it expands or collapses); anything
            // else opens.
            .capture_action(move |_: &Confirm, _, cx| {
                let s = st.read(cx);
                let Some(e) = s.selected_entry() else { return };
                if e.is_folder() {
                    return;
                }
                let id = e.item().id.to_string();
                em.event("open", &[("id", &id)]);
                cx.stop_propagation();
            })
            // Letters no binding took: type-to-select.
            .on_key_down(move |ev: &KeyDownEvent, _, cx| {
                let k = &ev.keystroke;
                let md = k.modifiers;
                if md.control || md.alt || md.platform || md.function {
                    return;
                }
                let Some(ch) = k.key_char.as_deref() else { return };
                if ch.is_empty() || ch.chars().any(char::is_control) {
                    return;
                }
                if type_ahead(&st2, &m2, ch, cx) {
                    cx.stop_propagation();
                }
            })
            .child(view.size_full())
            .into_any_element()
    }
}

fn sync(state: &Entity<TreeState>, meta: &Rc<RefCell<Meta>>, node: &NodeView, cx: &mut App) {
    let mut m = meta.borrow_mut();
    m.selectable = node.flag("selectable");
    m.multiple = node.flag("multiple");
    let items_changed = m.w_items.changed(node, "items");
    let mut exp_changed = m.w_expanded.changed(node, "expanded");
    let value_changed = m.w_value.changed(node, "value");
    // The files change when this node mirrors the user's expanding and
    // selecting to them too; only what differs from that is news.
    if exp_changed {
        let e = id_set(&node.text("expanded").unwrap_or_default());
        exp_changed = !echo(&mut m.sent_expanded, &e) && e != m.expanded;
        if exp_changed {
            m.expanded = e;
        }
    }
    // Some(selection) when a client wrote `value`.
    let mut written: Option<Option<SharedString>> = None;
    if value_changed {
        let v = id_set(&node.text("value").unwrap_or_default());
        if !echo(&mut m.sent_value, &v) && v != m.value {
            written = Some(v.last().map(|s| s.clone().into()));
            m.value = v;
        }
    }
    if !(items_changed || exp_changed || written.is_some()) {
        return;
    }
    let items = lines::<TreeItem>(node, "items");
    m.icons = items
        .iter()
        .filter_map(|i| i.icon.clone().map(|ic| (i.id.clone(), ic)))
        .collect();
    let parents: HashMap<String, String> = items
        .iter()
        .filter_map(|i| i.parent.clone().map(|p| (i.id.clone(), p)))
        .collect();
    let old_parents = std::mem::replace(&mut m.parents, parents);
    let expanded: HashSet<&str> = m.expanded.iter().map(|s| s.as_str()).collect();
    let kit = build(&items, &expanded);
    drop(m);
    let by_client = written.is_some();
    let had = state.update(cx, |s, cx| {
        let was = s.selected_index();
        let had = s.selected_item().map(|i| i.id.clone());
        s.set_items(kit, cx);
        // set_items drops Kit's selection: select the same item again (or,
        // if it's gone, its nearest ancestor still shown), or what a client
        // wrote to `value`.
        let ix = match &written {
            Some(want) => want.as_ref().and_then(|id| s.index_of(id)),
            None => had.as_ref().and_then(|id| reselect(s, id, was, &old_parents)),
        };
        s.set_selected_index(ix, cx);
        if let Some(ix) = ix
            && Some(ix) != was
        {
            s.scroll_to_item(ix, ScrollStrategy::Nearest);
        }
        had
    });
    // The observer doesn't hear of a change made while rendering: a
    // selection that moved because its item went is mirrored here.
    let now = state.read(cx).selected_item().map(|i| i.id.clone());
    let mut m = meta.borrow_mut();
    m.last_kit = now.clone();
    let moved = !by_client && now != had && m.selectable && !m.multiple;
    drop(m);
    if moved {
        select(meta, node, now.map(|i| vec![i.to_string()]).unwrap_or_default());
    }
}

/// Where the selection of `id` (at row `was`) goes after the rows changed:
/// its row, its nearest shown ancestor, or the row at the same place.
fn reselect(
    s: &TreeState,
    id: &SharedString,
    was: Option<usize>,
    parents: &HashMap<String, String>,
) -> Option<usize> {
    if let Some(ix) = s.index_of(id) {
        return Some(ix);
    }
    let mut cur = id.to_string();
    for _ in 0..64 {
        let Some(p) = parents.get(&cur) else { break };
        if let Some(ix) = s.index_of(&p.clone().into()) {
            return Some(ix);
        }
        cur = p.clone();
    }
    let n = rows(s);
    let ix = was?.min(n.checked_sub(1)?);
    enabled(s, ix).then_some(ix)
}
