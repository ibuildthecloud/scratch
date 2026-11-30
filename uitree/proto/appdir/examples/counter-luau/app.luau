--!strict
-- counter: the smallest Luau app. The count and the kept note are client
-- state (persist/), so they survive a restart; the note's input is widget
-- state, read when Enter is pressed.

local count = state.key("persist/count", 0)
local note = state.key("persist/note", nil :: string?)

ui.slots({
	count = function(n: UiNode): UiNode
		return ui.with(n, { text = count.get() })
	end,
	kept = function(n: UiNode): UiNode
		local kept = note.get()
		return ui.with(n, { text = if kept then "Kept: " .. kept else "Nothing kept yet" })
	end,
})

ui.on("click", "#inc", function() count.set(count.get() + 1) end)
ui.on("click", "#dec", function() count.set(count.get() - 1) end)
ui.on("click", "#reset", function() count.set(0) end)
ui.on("submit", "#note", function(ev: UiEvent)
	note.set(ui.value(ev.path))
	ui.ctl("set note value=''")
end)
