#pragma once

#include <algorithm>
#include <chrono>
#include <cstdint>

// Time in excess of the previous nominal frame duration, carried across
// cadence changes. The encoder never waits for the media clock.
class FrameClock {
    using Duration = std::chrono::nanoseconds;
    Duration debt{};

public:
    constexpr std::uint32_t advance(Duration late, Duration interval, Duration untilNext,
                                    bool skipped, bool independent) {
        Duration extra{};
        if (skipped) {
            // A still frame is a real clock boundary. Preserve any remaining
            // sub-threshold delay from the moving part of the stream.
            extra = late + debt;
            debt = {};
        } else if (independent) {
            debt = std::max(-interval, debt + late);
            // The capture scheduler can still reclaim up to one interval
            // before the next deadline. RTP SkipSamples is irreversible.
            const auto recoverable = interval - std::clamp(untilNext, Duration::zero(), interval);
            const auto lost = debt - recoverable;
            // Non-idle corrections are at least two frame intervals. At
            // that boundary limit any rounding ahead to half an interval
            // and carry the difference into the next observation.
            if (debt > interval * 2 && lost >= interval + interval / 2) {
                extra = std::max(interval * 2, lost);
                debt -= extra;
            }
        } else {
            debt = {};
        }
        const auto micros = std::chrono::duration_cast<std::chrono::microseconds>(extra).count();
        return static_cast<std::uint32_t>(std::clamp<std::int64_t>(micros, 0, 10'000'000));
    }
};
