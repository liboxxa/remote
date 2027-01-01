// Test-only replacement for the synthetic pattern in the capture loop.
// Keep the three font sizes in their own bands and scroll 13 rows per
// frame. Reuse one source texture to avoid timing a CPU rasterizer.
if (!scrollBase || resized) {
    D3D11_TEXTURE2D_DESC scrollDesc{};
    surface.texture->GetDesc(&scrollDesc);
    scrollBase.Reset();
    checkWin(device->CreateTexture2D(&scrollDesc, nullptr, &scrollBase), "scroll test texture");
    drawTextPattern(context.Get(), surface, 0);
    context->CopyResource(scrollBase.Get(), surface.texture.Get());
}
const auto [scrollWidth, scrollHeight] = surface.size;
for (unsigned band = 0; band < 3; ++band) {
    const unsigned top = (band * scrollHeight + 2) / 3;
    const unsigned bottom = ((band + 1) * scrollHeight + 2) / 3;
    const unsigned offset = (frames * 13u) % (bottom - top);
    D3D11_BOX area{0, top + offset, 0, scrollWidth, bottom, 1};
    context->CopySubresourceRegion(surface.texture.Get(), 0, 0, top, 0, scrollBase.Get(), 0, &area);
    if (offset) {
        D3D11_BOX wrap{0, top, 0, scrollWidth, top + offset, 1};
        context->CopySubresourceRegion(surface.texture.Get(), 0, 0, bottom - offset, 0, scrollBase.Get(), 0, &wrap);
    }
}
updated = true;
