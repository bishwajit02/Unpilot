// Unpilot C++ template. Ctrl+Enter compiles (C++20, -O0 -g) and runs.
// Add cases under tests/ (N.in / N.out) and use "Run tests" to check them.
#include <bits/stdc++.h>
using namespace std;

int main() {
    ios::sync_with_stdio(false);
    cin.tie(nullptr);

    int n;
    if (!(cin >> n)) return 0;
    long long sum = 0;
    for (int i = 0; i < n; i++) {
        long long x;
        cin >> x;
        sum += x;
    }
    cout << sum << "\n";
}
