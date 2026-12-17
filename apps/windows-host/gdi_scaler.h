#pragma once

#include <algorithm>
#include <cstdint>
#include <stdexcept>
#include <vector>
#include <emmintrin.h>

// Area filter for downsampling a top-down BGRA desktop. Compute overlap once
// for each axis. Fixed-point weights always sum to 256, including odd sizes.
class BgraDownscale {
    struct Span {
        unsigned first, last, left, center, right;
    };
    static std::vector<Span> axis(unsigned src, unsigned dst) {
        if (!dst || dst > src || src > 4096 || src > dst * 8)
            throw std::invalid_argument("Invalid CPU scaling ratio");
        std::vector<Span> spans;
        spans.reserve(dst);
        for (unsigned i = 0; i < dst; ++i) {
            const unsigned a = i * src, b = a + src;
            const unsigned first = a / dst, last = (b - 1) / dst;
            unsigned left = (((first + 1) * dst - a) * 256 + src / 2) / src;
            const unsigned center = (dst * 256 + src / 2) / src;
            const unsigned interior = first == last ? 0 : (last - first - 1) * center;
            left = std::min(left, 256u - interior);
            spans.push_back({first, last, left, center, 256 - left - interior});
        }
        return spans;
    }

    // Four independent unsigned 16-bit channels with one multiplication.
    static std::uint64_t channels(std::uint64_t pixel) {
        return (pixel | (pixel << 24)) & mask;
    }
    static std::uint32_t pixel(std::uint64_t sum) {
        sum = ((sum + 0x0080008000800080ull) >> 8) & mask;
        return static_cast<std::uint32_t>(sum | (sum >> 24));
    }
    static std::uint32_t average(const std::uint32_t* row, const Span& span, unsigned step) {
        auto sum = channels(row[span.first * step]) * span.left + channels(row[span.last * step]) * span.right;
        for (unsigned i = span.first + 1; i < span.last; ++i)
            sum += channels(row[i * step]) * span.center;
        return pixel(sum);
    }
public:
    BgraDownscale(unsigned w, unsigned h, unsigned width, unsigned height)
        : sourceWidth_(w), sourceHeight_(h), columns_(axis(w, width)), rows_(axis(h, height)),
          line_(w), output_(size_t(width) * height) {}

    const std::uint32_t* scale(const std::uint32_t* source) {
        auto* dest = output_.data();
        if (columns_.size() * 2 == sourceWidth_ && rows_.size() * 2 == sourceHeight_) {
            for (unsigned y = 0; y < sourceHeight_; y += 2) {
                const auto* top = source + y * sourceWidth_;
                const auto* bottom = top + sourceWidth_;
                unsigned i = 0;
                for (; i + 4 <= sourceWidth_; i += 4) {
                    const auto rows = _mm_avg_epu8(_mm_loadu_si128(reinterpret_cast<const __m128i*>(top + i)),
                                                    _mm_loadu_si128(reinterpret_cast<const __m128i*>(bottom + i)));
                    const auto pairs = _mm_avg_epu8(rows, _mm_srli_si128(rows, 4));
                    _mm_storel_epi64(reinterpret_cast<__m128i*>(dest), _mm_shuffle_epi32(pairs, _MM_SHUFFLE(0, 0, 2, 0)));
                    dest += 2;
                }
                if (i < sourceWidth_) {
                    const auto sum = channels(top[i]) + channels(top[i + 1]) +
                                     channels(bottom[i]) + channels(bottom[i + 1]);
                    *dest++ = pixel(sum * 64);
                }
            }
            return output_.data();
        }
        const auto zero = _mm_setzero_si128();
        const auto rounding = _mm_set1_epi16(128);
        for (const auto& y : rows_) {
            unsigned i = 0;
            for (; i + 4 <= sourceWidth_; i += 4) {
                auto low = rounding, high = rounding;
                for (unsigned j = y.first; j <= y.last; ++j) {
                    const auto weight = _mm_set1_epi16(static_cast<short>(
                        j == y.first ? y.left : j == y.last ? y.right : y.center));
                    const auto pixels = _mm_loadu_si128(reinterpret_cast<const __m128i*>(source + j * sourceWidth_ + i));
                    low = _mm_add_epi16(low, _mm_mullo_epi16(_mm_unpacklo_epi8(pixels, zero), weight));
                    high = _mm_add_epi16(high, _mm_mullo_epi16(_mm_unpackhi_epi8(pixels, zero), weight));
                }
                _mm_storeu_si128(reinterpret_cast<__m128i*>(line_.data() + i),
                    _mm_packus_epi16(_mm_srli_epi16(low, 8), _mm_srli_epi16(high, 8)));
            }
            for (; i < sourceWidth_; ++i) line_[i] = average(source + i, y, sourceWidth_);
            for (const auto& x : columns_) *dest++ = average(line_.data(), x, 1);
        }
        return output_.data();
    }
private:
    static constexpr std::uint64_t mask = 0x00ff00ff00ff00ffull;
    const unsigned sourceWidth_, sourceHeight_;
    std::vector<Span> columns_, rows_;
    std::vector<std::uint32_t> line_, output_;
};
