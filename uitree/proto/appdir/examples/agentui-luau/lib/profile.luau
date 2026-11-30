--!strict
-- profile: the profile menu (slot usermenu) and the settings dialog (slot
-- settings). agentui's handlers/over/usermenu and handlers/over/settings.
-- The settings are client state (persist/settings): the dialog's fields
-- start from it, and the profile, the menu, the theme and the terminal
-- follow it.

local T = require("lib/types")
local keys = require("lib/keys")
type Settings = T.Settings

local profile = {}

function profile.fillMenu(n: UiNode): UiNode
	return ui.set(ui.with(n), "email", { text = keys.settings.get().email })
end

-- The settings dialog's fields start from the settings (widget state:
-- what's typed then is the field's, and each change is kept).
function profile.fillSettings(n: UiNode): UiNode
	local s = keys.settings.get()
	local out = ui.with(n)
	ui.set(out, "f/name/in", { value = s.name })
	ui.set(out, "f/email/in", { value = s.email })
	ui.set(out, "f/theme/in", { value = s.theme })
	ui.set(out, "f/font/in", { value = s.font })
	ui.set(out, "f/notify/in", { value = s.notify })
	return out
end

-- declare(out): what follows the settings outside the dialog, into the
-- split (out): the terminal's font size, and the theme (a resource: it's
-- $ui/theme/mode, outside the tree).
function profile.declare(out: UiNode)
	local s = keys.settings.get()
	ui.set(out, "left/term", { style = { ["text-size=" .. s.font] = true } })
	ui.resource({
		key = "theme",
		params = { theme = s.theme },
		start = function(p: any): (() -> ())?
			ui.write("theme/mode", tostring(p.theme) .. "\n")
			return nil
		end,
	})
end

function profile.setup(openSecrets: () -> ())
	ui.on("change", "#set:*", function(ev: UiEvent)
		local k = ev.key:sub(5)
		local v = ui.value(ev.path)
		local s: Settings = table.clone(keys.settings.get())
		if k == "name" then s.name = v
		elseif k == "email" then s.email = v
		elseif k == "theme" then s.theme = v
		elseif k == "font" then s.font = v
		elseif k == "notify" then s.notify = v
		else return end
		keys.settings.set(s)
	end)
	ui.on("click", "#settings:done", function() ui.close("settings") end)
	ui.on("click", "#menu:*", function(ev: UiEvent)
		ui.close("usermenu")
		if ev.key == "menu:settings" then
			ui.reset("over/settings")
			ui.open("settings")
		elseif ev.key == "menu:secrets" then openSecrets()
		elseif ev.key == "menu:keys" then ui.notify("info", "Keyboard shortcuts: not built yet")
		elseif ev.key == "menu:help" then ui.notify("info", "Help: not built yet")
		elseif ev.key == "menu:logout" then ui.notify("warning", "Logged out (not really)") end
	end)
end

return profile
