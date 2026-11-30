// check.h: Luau's type checker, strict, over files under a root (check.cpp).
#pragma once
#include <string>
#include <vector>

std::vector<std::string> luauCheck(const std::string& root, const std::vector<std::string>& files, const std::string& defs);
