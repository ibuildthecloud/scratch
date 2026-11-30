// check: Luau's type checker, in strict mode, over an app (or the
// runtime) before it runs. Types are enforced: code that doesn't check
// isn't loaded.
//
//	check(root, files, defs) -> errors
//
// root is the directory requires are relative to (require("lib/util") is
// ROOT/lib/util.luau). defs is a definitions source (declare …) for the
// globals the code runs with: the runtime's API, or `host`. Every file is
// strict, whatever it says: a file asking for less (--!nonstrict,
// --!nocheck) is an error.
#include "Luau/BuiltinDefinitions.h"
#include "Luau/Config.h"
#include "Luau/ConfigResolver.h"
#include "Luau/Frontend.h"
#include "Luau/Parser.h"

#include <fstream>
#include <sstream>
#include <string>
#include <vector>

#include "check.h"

namespace {

std::optional<std::string> slurp(const std::string& path) {
	std::ifstream f(path, std::ios::binary);
	if (!f) return std::nullopt;
	std::stringstream s;
	s << f.rdbuf();
	return s.str();
}

struct Resolver : Luau::FileResolver {
	std::string root;
	std::vector<std::string>* problems;

	std::optional<Luau::SourceCode> readSource(const Luau::ModuleName& name) override {
		auto s = slurp(root + "/" + name);
		if (!s) return std::nullopt;
		for (const char* weak : {"--!nonstrict", "--!nocheck"})
			if (s->find(weak) != std::string::npos)
				problems->push_back(name + ": " + weak + " isn't allowed: every file is strict");
		return Luau::SourceCode{*s, Luau::SourceCode::Module};
	}

	std::optional<Luau::ModuleInfo> resolveModule(const Luau::ModuleInfo*, Luau::AstExpr* node, const Luau::TypeCheckLimits&) override {
		auto* e = node->as<Luau::AstExprConstantString>();
		if (!e) return std::nullopt;
		std::string p(e->value.data, e->value.size);
		if (p.rfind("./", 0) == 0) p = p.substr(2);
		if (p.size() < 5 || p.substr(p.size() - 5) != ".luau") p += ".luau";
		return Luau::ModuleInfo{p};
	}
};

struct StrictConfig : Luau::ConfigResolver {
	Luau::Config config;
	StrictConfig() { config.mode = Luau::Mode::Strict; }
	const Luau::Config& getConfig(const Luau::ModuleName&, const Luau::TypeCheckLimits&) const override { return config; }
};

} // namespace

std::vector<std::string> luauCheck(const std::string& root, const std::vector<std::string>& files, const std::string& defs) {
	std::vector<std::string> problems;
	Resolver resolver;
	resolver.root = root;
	resolver.problems = &problems;
	StrictConfig config;
	Luau::FrontendOptions opts;
	Luau::Frontend frontend(Luau::SolverMode::New, &resolver, &config, opts);
	Luau::registerBuiltinGlobals(frontend, frontend.globals);
	if (!defs.empty()) {
		auto r = frontend.loadDefinitionFile(frontend.globals, frontend.globals.globalScope, defs, "@appdir", false);
		if (!r.success) {
			for (const auto& e : r.parseResult.errors)
				problems.push_back("definitions:" + std::to_string(e.getLocation().begin.line + 1) + ": " + e.getMessage());
			if (r.module)
				for (const auto& e : r.module->errors)
					problems.push_back("definitions:" + std::to_string(e.location.begin.line + 1) + ": " + Luau::toString(e));
			return problems;
		}
	}
	Luau::freeze(frontend.globals.globalTypes);
	for (const auto& f : files) {
		Luau::CheckResult r;
		try {
			r = frontend.check(f);
		} catch (const std::exception& e) {
			problems.push_back(f + ": " + e.what());
			continue;
		}
		for (const auto& e : r.errors) {
			std::string where = e.moduleName + ":" + std::to_string(e.location.begin.line + 1);
			problems.push_back(where + ": " + Luau::toString(e, Luau::TypeErrorToStringOptions{frontend.fileResolver}));
		}
	}
	// Each problem once (a module required by several files is checked once,
	// but its errors come back with each).
	std::vector<std::string> out;
	for (const auto& p : problems)
		if (std::find(out.begin(), out.end(), p) == out.end()) out.push_back(p);
	return out;
}
