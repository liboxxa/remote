#include "frame_clock.h"

namespace {
using namespace std::chrono_literals;

// A delayed capture can be followed by an already scheduled frame. Do not
// bill the whole delay and get ahead of independent Opus playback.
constexpr bool recoversShortDelay() {
    FrameClock clock;
    return clock.advance(36ms, 16ms, 0ms, false, true) == 0 &&
           clock.advance(-8ms, 16ms, 8ms, false, true) == 0 &&
           clock.advance(-8ms, 16ms, 16ms, false, true) == 0 &&
           clock.advance(240ms, 16ms, 16ms, true, true) == 260000;
}

constexpr bool accountsForPipeAndIdle() {
    FrameClock clock;
    if (clock.advance(90ms, 16ms, 3ms, false, true) != 77000) return false;
    if (clock.advance(-13ms, 16ms, 16ms, false, true) != 0) return false;
    // A smaller unresolved delay cannot disappear on the first still frame.
    if (clock.advance(9ms, 16ms, 7ms, false, true) != 0) return false;
    return clock.advance(225ms, 16ms, 16ms, true, true) == 234000;
}

constexpr bool boundsRounding() {
    FrameClock clock;
    return clock.advance(40ms, 16ms, 0ms, false, true) == 32000 &&
           clock.advance(-16ms, 16ms, 16ms, false, true) == 0 &&
           clock.advance(240ms, 16ms, 16ms, true, true) == 232000;
}

constexpr bool boundedUnderLoad() {
    FrameClock clock;
    std::int64_t emitted = 0;
    for (int i = 1; i <= 200; ++i) {
        emitted += clock.advance(12ms, 16ms, 0ms, false, true);
        const auto outstanding = 12000LL * i - emitted;
        if (outstanding < 0 || outstanding > 48000) return false;
    }
    return clock.advance(30s, 16ms, 0ms, false, true) == 10000000 &&
           clock.advance(0ms, 16ms, 16ms, false, true) == 0;
}

constexpr bool legacyIdleOnly() {
    FrameClock clock;
    return clock.advance(80ms, 33ms, 0ms, false, false) == 0 &&
           clock.advance(217ms, 33ms, 33ms, true, false) == 217000;
}

static_assert(recoversShortDelay(), "media clock overcharged a brief stall");
static_assert(accountsForPipeAndIdle(), "media clock lost time around an idle transition");
static_assert(boundsRounding(), "residual rounding was not carried into the next gap");
static_assert(boundedUnderLoad(), "media clock diverged on sustained backpressure");
static_assert(legacyIdleOnly(), "idle-only stream timing changed");
} // namespace
