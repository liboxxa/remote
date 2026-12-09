cmake_minimum_required(VERSION 3.23)
project(romate_windows LANGUAGES CXX)

if(NOT WIN32 OR NOT MSVC)
    message(FATAL_ERROR "The Windows probe requires MSVC and the Windows SDK")
endif()

add_executable(romate-probe main.cpp)
target_compile_features(romate-probe PRIVATE cxx_std_20)
target_compile_definitions(romate-probe PRIVATE WIN32_LEAN_AND_MEAN NOMINMAX)
target_compile_options(romate-probe PRIVATE /W4 /WX /utf-8)
target_link_libraries(romate-probe PRIVATE d3d11 dxgi mf mfplat mfreadwrite mfuuid ole32 user32)
