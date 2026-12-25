// Run as a second process in one serving container, using its XRE headers
// and library. The peer container stays live while the partial allocations are held.
#include <xpu/runtime.h>

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <thread>
#include <vector>

int main(int argc, char **argv) {
    if (argc != 2) {
        std::fprintf(stderr, "usage: native_quota 24|48\n");
        return 2;
    }
    char *end;
    long quota = std::strtol(argv[1], &end, 10);
    if (*end || (quota != 24 && quota != 48)) return 2;
    int count = 0;
    int rc = xpu_device_count(&count);
    if (rc || count != 1) {
        std::fprintf(stderr, "xpu_device_count: rc=%d count=%d\n", rc, count);
        return 2;
    }

    rc = xpu_set_device(0);
    if (rc) {
        std::fprintf(stderr, "xpu_set_device: %d\n", rc);
        return 2;
    }
    const char *bdf = std::getenv("GPUWORKS_XPU_VF_BDF");
    const char *bytes = std::getenv("GPUWORKS_XPU_VF_BYTES");
    char expected_bytes[32];
    std::snprintf(expected_bytes, sizeof(expected_bytes), "%llu",
                  static_cast<unsigned long long>(quota) << 30);
    uint64_t address = 0;
    if (!bytes || std::strcmp(bytes, expected_bytes) || !bdf ||
        xpu_device_get_attr(&address, XPUATTR_PCI_ADDRESS, 0)) {
        std::fprintf(stderr, "missing or unverified GPUWorks VF grant\n");
        return 2;
    }
    char actual[32];
    std::snprintf(actual, sizeof(actual), "%04x:%02x:%02x.%x",
                  unsigned(address >> 16), unsigned(address >> 8) & 255,
                  unsigned(address >> 3) & 31, unsigned(address) & 7);
    if (std::strcmp(bdf, actual)) {
        std::fprintf(stderr, "expected VF %s, runtime reports %s\n", bdf, actual);
        return 2;
    }
    const size_t step = 256UL << 20;
    std::vector<void *> held;
    int result = 1;
    for (long i = 0; i <= quota * 4; ++i) {
        void *p = nullptr;
        rc = xpu_malloc(&p, step);
        if (rc != 0 || !p) {
            std::printf("xpu_malloc rc=%d held=%zu MiB; holding for peer check (10s)\n",
                        rc, held.size() * 256);
            std::fflush(stdout);
            if ((rc == XPUERR_NOMEM || rc == -XPUERR_NOMEM) && !held.empty() && !p) result = 0;
            std::this_thread::sleep_for(std::chrono::seconds(10));
            break;
        }
        held.push_back(p);
    }
    if (held.size() > size_t(quota * 4))
        std::fprintf(stderr, "quota exceeded: allocated %zu MiB\n", held.size() * 256);
    for (void *p : held) {
        rc = xpu_free(p);
        if (rc) {
            std::fprintf(stderr, "xpu_free: %d\n", rc);
            result = 1;
        }
    }
    return result;
}
