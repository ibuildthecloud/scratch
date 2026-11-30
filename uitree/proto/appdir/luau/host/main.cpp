// luauhost: the Luau runtime's host. A static Linux program run in h9. It
// gives Luau one global, `host`, with a few native calls, and runs the
// runtime script named on its command line (runtime/init.luau), which is
// the loop and everything else. App code never sees `host`: the runtime
// loads it with an environment of its own (host.load), so the app reaches
// files only through the runtime's API.
//
// Threads never touch Lua. Blocking work (a stream's lines, a read of a
// backend, a ctl write that waits for its answer, a timer) runs on a
// thread of its own and queues an event; host.wait() takes the next one
// in the loop.
//
//	host.read(path)		-> string | nil, err	(sync: local files)
//	host.write(path, data, how)	-> true | nil, err	how "w": create or
//				truncate; "u": as it is (a ctl file)
//	host.append(path, data)
//	host.ctl(path, line)	-> answer | nil, err	write, then read the
//				answer on the same open (dbx9p's ctl)
//	host.ls(path)		-> { {name, dir, size, mtime} } | nil, err
//	host.stat(path)		-> {dir, size, mtime} | nil
//	host.mkdir(path), host.remove(path)	-> true | nil, err
//	host.async(id, op, ...)	op "read" path, "ls" path, "ctl" path line:
//				later an event {kind="done", id, ok, value|err}
//	host.stream(id, path)	each line: {kind="line", id, line}; at the
//				end {kind="end", id, err}
//	host.timer(id, ms)	{kind="timer", id}
//	host.pipe(id, rw, out, keys)	-> pid: a child copies rw -> out and
//				keys -> rw; {kind="pipe-end", id} when it exits
//	host.kill(pid)
//	host.wait(ms)		-> the next event, or nil after ms (-1: wait)
//	host.load(src, name, env)	-> function | nil, err (env: its globals)
//	host.now()		-> seconds, as a number
//	host.getenv(name)	-> string | nil
//	host.log(s)		to standard error
//	host.check(root, files, defs)	-> { error } (empty: it checks): Luau's
//				type checker, strict, over files under root, with
//				defs (declare …) for its globals
//
// luauhost --check ROOT DEFS FILE...: the same from the command line (the
// build checks the runtime with it).
#include "lua.h"
#include "lualib.h"
#include "luacode.h"
#include "check.h"

#include <cerrno>
#include <chrono>
#include <condition_variable>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <deque>
#include <dirent.h>
#include <fcntl.h>
#include <mutex>
#include <string>
#include <sys/stat.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>
#include <vector>

struct Event {
	std::string kind;
	std::string id;
	bool ok = true;
	std::string a; // line, value or error
	std::vector<std::string> list; // an ls: "d name" / "f name"
};

static std::mutex mu;
static std::condition_variable cv;
static std::deque<Event> queue;

static void push(Event e) {
	{
		std::lock_guard<std::mutex> g(mu);
		queue.push_back(std::move(e));
	}
	cv.notify_one();
}

static std::string errstr(int e) { return std::string(strerror(e)); }

// readall: a whole file, by reads until end of file.
static bool readall(const std::string& path, std::string& out, std::string& err) {
	int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC);
	if (fd < 0) { err = errstr(errno); return false; }
	char buf[65536];
	for (;;) {
		ssize_t n = read(fd, buf, sizeof buf);
		if (n < 0) { if (errno == EINTR) continue; err = errstr(errno); close(fd); return false; }
		if (n == 0) break;
		out.append(buf, n);
	}
	close(fd);
	return true;
}

static bool writeall(int fd, const char* p, size_t n, std::string& err) {
	while (n > 0) {
		ssize_t w = write(fd, p, n);
		if (w < 0) { if (errno == EINTR) continue; err = errstr(errno); return false; }
		p += w; n -= w;
	}
	return true;
}

static bool writefile(const std::string& path, const std::string& data, bool create, std::string& err) {
	int fd = open(path.c_str(), create ? (O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC) : (O_WRONLY | O_CLOEXEC), 0644);
	if (fd < 0) { err = errstr(errno); return false; }
	// One write: a ctl's lines apply together.
	bool ok = writeall(fd, data.data(), data.size(), err);
	if (close(fd) < 0 && ok) { err = errstr(errno); ok = false; }
	return ok;
}

// ctlwrite: one line to a ctl file and its answer on the same open.
static bool ctlwrite(const std::string& path, const std::string& line, std::string& answer, std::string& err) {
	int fd = open(path.c_str(), O_RDWR | O_CLOEXEC);
	if (fd < 0) { err = errstr(errno); return false; }
	std::string l = line + "\n";
	std::string werr;
	bool wok = writeall(fd, l.data(), l.size(), werr);
	char buf[8192];
	ssize_t n = pread(fd, buf, sizeof buf, 0);
	if (n > 0) answer.assign(buf, n);
	close(fd);
	while (!answer.empty() && (answer.back() == '\n' || answer.back() == ' ')) answer.pop_back();
	if (answer.rfind("error: ", 0) == 0) { err = answer.substr(7); return false; }
	if (!wok) { err = answer.empty() ? werr : answer; return false; }
	return true;
}

static bool listdir(const std::string& path, std::vector<std::string>& out, std::string& err) {
	DIR* d = opendir(path.c_str());
	if (!d) { err = errstr(errno); return false; }
	while (dirent* e = readdir(d)) {
		std::string n = e->d_name;
		if (n == "." || n == "..") continue;
		bool dir = e->d_type == DT_DIR;
		if (e->d_type == DT_UNKNOWN || e->d_type == DT_LNK) {
			struct stat st;
			if (stat((path + "/" + n).c_str(), &st) == 0) dir = S_ISDIR(st.st_mode);
		}
		out.push_back(std::string(dir ? "d " : "f ") + n);
	}
	closedir(d);
	return true;
}

// ---- Lua side ----

static int fail(lua_State* L, const std::string& err) {
	lua_pushnil(L);
	lua_pushstring(L, err.c_str());
	return 2;
}

static int h_read(lua_State* L) {
	std::string out, err;
	if (!readall(luaL_checkstring(L, 1), out, err)) return fail(L, err);
	lua_pushlstring(L, out.data(), out.size());
	return 1;
}

static int h_write(lua_State* L) {
	size_t n;
	const char* d = luaL_checklstring(L, 2, &n);
	const char* how = luaL_optstring(L, 3, "w");
	std::string err;
	if (!writefile(luaL_checkstring(L, 1), std::string(d, n), how[0] == 'w', err)) return fail(L, err);
	lua_pushboolean(L, 1);
	return 1;
}

static int h_append(lua_State* L) {
	size_t n;
	const char* d = luaL_checklstring(L, 2, &n);
	int fd = open(luaL_checkstring(L, 1), O_WRONLY | O_CREAT | O_APPEND | O_CLOEXEC, 0644);
	if (fd >= 0) {
		std::string err;
		writeall(fd, d, n, err);
		close(fd);
	}
	return 0;
}

static int h_ctl(lua_State* L) {
	std::string answer, err;
	if (!ctlwrite(luaL_checkstring(L, 1), luaL_checkstring(L, 2), answer, err)) return fail(L, err);
	lua_pushlstring(L, answer.data(), answer.size());
	return 1;
}

static void pushlist(lua_State* L, const std::string& dir, const std::vector<std::string>& ents, bool withstat) {
	lua_createtable(L, (int)ents.size(), 0);
	int i = 1;
	for (const auto& e : ents) {
		lua_createtable(L, 0, 4);
		lua_pushstring(L, e.c_str() + 2);
		lua_setfield(L, -2, "name");
		lua_pushboolean(L, e[0] == 'd');
		lua_setfield(L, -2, "dir");
		if (withstat) {
			struct stat st;
			if (stat((dir + "/" + (e.c_str() + 2)).c_str(), &st) == 0) {
				lua_pushnumber(L, (double)st.st_size);
				lua_setfield(L, -2, "size");
				lua_pushnumber(L, (double)st.st_mtim.tv_sec + st.st_mtim.tv_nsec / 1e9);
				lua_setfield(L, -2, "mtime");
			}
		}
		lua_rawseti(L, -2, i++);
	}
}

static int h_ls(lua_State* L) {
	const char* p = luaL_checkstring(L, 1);
	std::vector<std::string> ents;
	std::string err;
	if (!listdir(p, ents, err)) return fail(L, err);
	pushlist(L, p, ents, lua_toboolean(L, 2));
	return 1;
}

static int h_stat(lua_State* L) {
	struct stat st;
	if (stat(luaL_checkstring(L, 1), &st) != 0) { lua_pushnil(L); return 1; }
	lua_createtable(L, 0, 3);
	lua_pushboolean(L, S_ISDIR(st.st_mode));
	lua_setfield(L, -2, "dir");
	lua_pushnumber(L, (double)st.st_size);
	lua_setfield(L, -2, "size");
	lua_pushnumber(L, (double)st.st_mtim.tv_sec + st.st_mtim.tv_nsec / 1e9);
	lua_setfield(L, -2, "mtime");
	return 1;
}

static int h_mkdir(lua_State* L) {
	if (mkdir(luaL_checkstring(L, 1), 0755) != 0 && errno != EEXIST) return fail(L, errstr(errno));
	lua_pushboolean(L, 1);
	return 1;
}

static int h_remove(lua_State* L) {
	const char* p = luaL_checkstring(L, 1);
	if (remove(p) != 0) return fail(L, errstr(errno));
	lua_pushboolean(L, 1);
	return 1;
}

static int h_async(lua_State* L) {
	std::string id = luaL_checkstring(L, 1);
	std::string op = luaL_checkstring(L, 2);
	std::string a = luaL_checkstring(L, 3);
	std::string b = luaL_optstring(L, 4, "");
	std::thread([id, op, a, b] {
		Event e;
		e.kind = "done";
		e.id = id;
		std::string err;
		if (op == "read") e.ok = readall(a, e.a, err);
		else if (op == "ls") e.ok = listdir(a, e.list, err);
		else if (op == "ctl") e.ok = ctlwrite(a, b, e.a, err);
		else { e.ok = false; err = "unknown op " + op; }
		if (!e.ok) e.a = err;
		push(std::move(e));
	}).detach();
	return 0;
}

static int h_stream(lua_State* L) {
	std::string id = luaL_checkstring(L, 1);
	std::string path = luaL_checkstring(L, 2);
	std::thread([id, path] {
		int fd = open(path.c_str(), O_RDONLY | O_CLOEXEC);
		if (fd < 0) {
			Event e; e.kind = "end"; e.id = id; e.ok = false; e.a = errstr(errno);
			push(std::move(e));
			return;
		}
		std::string rest;
		char buf[65536];
		std::string err;
		for (;;) {
			ssize_t n = read(fd, buf, sizeof buf);
			if (n < 0) { if (errno == EINTR) continue; err = errstr(errno); break; }
			if (n == 0) break;
			rest.append(buf, n);
			size_t i;
			while ((i = rest.find('\n')) != std::string::npos) {
				Event e; e.kind = "line"; e.id = id; e.a = rest.substr(0, i);
				rest.erase(0, i + 1);
				push(std::move(e));
			}
		}
		close(fd);
		Event e; e.kind = "end"; e.id = id; e.ok = err.empty(); e.a = err;
		push(std::move(e));
	}).detach();
	return 0;
}

static int h_timer(lua_State* L) {
	std::string id = luaL_checkstring(L, 1);
	double ms = luaL_checknumber(L, 2);
	std::thread([id, ms] {
		std::this_thread::sleep_for(std::chrono::microseconds((long long)(ms * 1000)));
		Event e; e.kind = "timer"; e.id = id;
		push(std::move(e));
	}).detach();
	return 0;
}

// copy: from one fd to another until either end.
static void copy(int from, int to) {
	char buf[65536];
	for (;;) {
		ssize_t n = read(from, buf, sizeof buf);
		if (n < 0 && errno == EINTR) continue;
		if (n <= 0) return;
		std::string err;
		if (!writeall(to, buf, n, err)) return;
	}
}

static int h_pipe(lua_State* L) {
	std::string id = luaL_checkstring(L, 1);
	std::string rw = luaL_checkstring(L, 2), out = luaL_checkstring(L, 3), keys = luaL_checkstring(L, 4);
	pid_t pid = fork();
	if (pid < 0) return fail(L, errstr(errno));
	if (pid == 0) {
		// The child: rw opened once (one attach), both ways.
		int a = open(rw.c_str(), O_RDWR);
		int o = open(out.c_str(), O_WRONLY);
		int k = open(keys.c_str(), O_RDONLY);
		if (a < 0 || o < 0 || k < 0) _exit(1);
		std::thread([k, a] { copy(k, a); }).detach();
		copy(a, o);
		_exit(0);
	}
	std::thread([id, pid] {
		int st;
		while (waitpid(pid, &st, 0) < 0 && errno == EINTR) {}
		Event e; e.kind = "pipe-end"; e.id = id;
		push(std::move(e));
	}).detach();
	lua_pushnumber(L, pid);
	return 1;
}

static int h_kill(lua_State* L) {
	kill((pid_t)luaL_checknumber(L, 1), SIGKILL);
	return 0;
}

static int h_wait(lua_State* L) {
	double ms = luaL_optnumber(L, 1, -1);
	Event e;
	{
		std::unique_lock<std::mutex> g(mu);
		if (ms < 0) cv.wait(g, [] { return !queue.empty(); });
		else if (!cv.wait_for(g, std::chrono::microseconds((long long)(ms * 1000)), [] { return !queue.empty(); })) {
			lua_pushnil(L);
			return 1;
		}
		e = std::move(queue.front());
		queue.pop_front();
	}
	lua_createtable(L, 0, 4);
	lua_pushstring(L, e.kind.c_str());
	lua_setfield(L, -2, "kind");
	lua_pushstring(L, e.id.c_str());
	lua_setfield(L, -2, "id");
	lua_pushboolean(L, e.ok);
	lua_setfield(L, -2, "ok");
	if (e.kind == "done" && e.ok && !e.list.empty()) {
		pushlist(L, "", e.list, false);
		lua_setfield(L, -2, "value");
	} else if (e.kind == "done" && e.ok) {
		lua_pushlstring(L, e.a.data(), e.a.size());
		lua_setfield(L, -2, "value");
		// An empty listing is a list too.
		lua_createtable(L, 0, 0);
		lua_setfield(L, -2, "list");
	} else {
		lua_pushlstring(L, e.a.data(), e.a.size());
		lua_setfield(L, -2, e.kind == "line" ? "line" : "err");
	}
	return 1;
}

static int h_load(lua_State* L) {
	size_t n;
	const char* src = luaL_checklstring(L, 1, &n);
	const char* name = luaL_checkstring(L, 2);
	size_t bn;
	char* bc = luau_compile(src, n, nullptr, &bn);
	std::string chunk = std::string("@") + name;
	int r = luau_load(L, chunk.c_str(), bc, bn, 0);
	free(bc);
	if (r != 0) {
		std::string err = lua_tostring(L, -1);
		lua_pop(L, 1);
		return fail(L, err);
	}
	if (lua_istable(L, 3)) {
		lua_pushvalue(L, 3);
		lua_setfenv(L, -2);
	}
	return 1;
}

static int h_now(lua_State* L) {
	auto t = std::chrono::system_clock::now().time_since_epoch();
	lua_pushnumber(L, std::chrono::duration<double>(t).count());
	return 1;
}

static int h_getenv(lua_State* L) {
	const char* v = getenv(luaL_checkstring(L, 1));
	if (v) lua_pushstring(L, v); else lua_pushnil(L);
	return 1;
}

static int h_log(lua_State* L) {
	size_t n;
	const char* s = luaL_checklstring(L, 1, &n);
	fwrite(s, 1, n, stderr);
	fputc('\n', stderr);
	return 0;
}

static int h_check(lua_State* L) {
	std::string root = luaL_checkstring(L, 1);
	luaL_checktype(L, 2, LUA_TTABLE);
	std::vector<std::string> files;
	for (int i = 1;; i++) {
		lua_rawgeti(L, 2, i);
		if (lua_isnil(L, -1)) { lua_pop(L, 1); break; }
		files.push_back(lua_tostring(L, -1));
		lua_pop(L, 1);
	}
	std::string defs = luaL_optstring(L, 3, "");
	std::vector<std::string> errs = luauCheck(root, files, defs);
	lua_createtable(L, (int)errs.size(), 0);
	for (size_t i = 0; i < errs.size(); i++) {
		lua_pushstring(L, errs[i].c_str());
		lua_rawseti(L, -2, (int)i + 1);
	}
	return 1;
}

// require(name): a runtime module, ROOT/name.luau (ROOT: the runtime
// script's directory), loaded once, with the runtime's globals. The type
// checker follows the same requires (host/check.cpp).
static std::string rootdir = ".";
static int h_require(lua_State* L) {
	std::string name = luaL_checkstring(L, 1);
	if (name.rfind("./", 0) == 0) name = name.substr(2);
	lua_getfield(L, LUA_REGISTRYINDEX, "appdir.modules");
	lua_getfield(L, -1, name.c_str());
	if (!lua_isnil(L, -1)) return 1;
	lua_pop(L, 1);
	std::string src, err;
	std::string path = rootdir + "/" + name + ".luau";
	if (!readall(path, src, err)) luaL_error(L, "require %s: %s", name.c_str(), err.c_str());
	size_t bn;
	char* bc = luau_compile(src.data(), src.size(), nullptr, &bn);
	int r = luau_load(L, ("@" + name + ".luau").c_str(), bc, bn, 0);
	free(bc);
	if (r != 0) lua_error(L);
	lua_call(L, 0, 1);
	lua_pushvalue(L, -1);
	lua_setfield(L, -3, name.c_str());
	return 1;
}

static const luaL_Reg hostlib[] = {
	{"read", h_read}, {"write", h_write}, {"append", h_append}, {"ctl", h_ctl},
	{"ls", h_ls}, {"stat", h_stat}, {"mkdir", h_mkdir}, {"remove", h_remove},
	{"async", h_async}, {"stream", h_stream}, {"timer", h_timer},
	{"pipe", h_pipe}, {"kill", h_kill}, {"wait", h_wait},
	{"load", h_load}, {"now", h_now}, {"getenv", h_getenv}, {"log", h_log},
	{"check", h_check},
	{nullptr, nullptr},
};

int main(int argc, char** argv) {
	if (argc < 2) {
		fprintf(stderr, "usage: luauhost RUNTIME.luau [ARG...]\n");
		return 2;
	}
	signal(SIGPIPE, SIG_IGN);
	if (std::string(argv[1]) == "--check") {
		if (argc < 5) { fprintf(stderr, "usage: luauhost --check ROOT DEFS FILE...\n"); return 2; }
		std::string defs, err;
		if (!readall(argv[3], defs, err)) { fprintf(stderr, "luauhost: %s: %s\n", argv[3], err.c_str()); return 1; }
		std::vector<std::string> files(argv + 4, argv + argc);
		auto errs = luauCheck(argv[2], files, defs);
		for (const auto& e : errs) fprintf(stderr, "%s\n", e.c_str());
		return errs.empty() ? 0 : 1;
	}
	lua_State* L = luaL_newstate();
	luaL_openlibs(L);
	lua_newtable(L);
	luaL_register(L, nullptr, hostlib);
	lua_createtable(L, argc, 0);
	for (int i = 1; i < argc; i++) {
		lua_pushstring(L, argv[i]);
		lua_rawseti(L, -2, i);
	}
	lua_setfield(L, -2, "args");
	lua_setglobal(L, "host");
	{
		std::string a = argv[1];
		size_t i = a.find_last_of('/');
		if (i != std::string::npos) rootdir = a.substr(0, i);
	}
	lua_newtable(L);
	lua_setfield(L, LUA_REGISTRYINDEX, "appdir.modules");
	lua_pushcfunction(L, h_require, "require");
	lua_setglobal(L, "require");
	std::string src, err;
	if (!readall(argv[1], src, err)) {
		fprintf(stderr, "luauhost: %s: %s\n", argv[1], err.c_str());
		return 1;
	}
	size_t bn;
	char* bc = luau_compile(src.data(), src.size(), nullptr, &bn);
	std::string chunk = std::string("@") + argv[1];
	if (luau_load(L, chunk.c_str(), bc, bn, 0) != 0) {
		fprintf(stderr, "luauhost: %s\n", lua_tostring(L, -1));
		return 1;
	}
	free(bc);
	if (lua_pcall(L, 0, 0, 0) != 0) {
		fprintf(stderr, "luauhost: %s\n", lua_tostring(L, -1));
		return 1;
	}
	return 0;
}
