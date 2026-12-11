"""Access the default Windows render endpoint for audio integration tests."""
import ctypes
import uuid


def default_endpoint_muted(set_to=None):
    ole = ctypes.OleDLL("ole32")
    ptr = ctypes.c_void_p

    def guid(value):
        return ctypes.create_string_buffer(uuid.UUID(value).bytes_le)

    def invoke(obj, index, types, *args):
        table = ctypes.cast(obj, ctypes.POINTER(ctypes.POINTER(ptr))).contents
        call = ctypes.WINFUNCTYPE(ctypes.c_long, ptr, *types)(table[index])
        hr = call(obj, *args)
        if hr < 0:
            raise OSError(f"Core Audio HRESULT {hr & 0xffffffff:#x}")

    ole.CoInitialize(None)
    enum, device, volume = ptr(), ptr(), ptr()
    try:
        ole.CoCreateInstance(guid("bcde0395-e52f-467c-8e3d-c4579291692e"), None, 1,
                             guid("a95664d2-9614-4f35-a746-de8db63617e6"), ctypes.byref(enum))
        invoke(enum, 4, [ctypes.c_int, ctypes.c_int, ptr], 0, 0, ctypes.byref(device))
        invoke(device, 3, [ptr, ctypes.c_ulong, ptr, ptr], guid("5cdf2c82-841e-4546-9722-0cf74078229a"),
               1, None, ctypes.byref(volume))
        if set_to is not None:
            invoke(volume, 14, [ctypes.c_int, ptr], int(set_to), None)
        muted = ctypes.c_int()
        invoke(volume, 15, [ptr], ctypes.byref(muted))
        return bool(muted.value)
    finally:
        for obj in (volume, device, enum):
            if obj:
                invoke(obj, 2, [])
        ole.CoUninitialize()
