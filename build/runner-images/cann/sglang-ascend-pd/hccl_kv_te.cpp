#include <acl/acl.h>
#include <hccl/hccl.h>

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>

struct HcclKvDevice {
    int device_id;
    aclrtStream copy_stream;
    aclrtStream hccl_stream;
    void *stage_buf[2];
    aclrtEvent copy_done[2];
    aclrtEvent hccl_done[2];
    size_t slot_cap;
};

struct HcclKvPeer {
    HcclKvDevice *dev;
    HcclComm comm;
    int peer_rank;
};

static inline bool is_hbm_ptr(uint64_t p) {
    return p >= 0x100000000000ULL && p < 0x200000000000ULL;
}

static inline int enqueue_pack_coalesced(
    HcclKvDevice *dev,
    void *dst_buf,
    const uint64_t *ptrs,
    const uint64_t *lens,
    int start,
    int end,
    size_t *out_bytes,
    int *out_copies) {
    size_t off = 0;
    int copies = 0;
    for (int i = start; i < end; i++) {
        uint64_t base = ptrs[i];
        size_t run_len = static_cast<size_t>(lens[i]);
        bool hbm = is_hbm_ptr(base);
        while (i + 1 < end &&
               ptrs[i + 1] == base + run_len &&
               is_hbm_ptr(ptrs[i + 1]) == hbm) {
            run_len += static_cast<size_t>(lens[i + 1]);
            i++;
        }
        if (off + run_len > dev->slot_cap) {
            return -9001;
        }
        aclrtMemcpyKind kind = hbm ? ACL_MEMCPY_DEVICE_TO_DEVICE : ACL_MEMCPY_HOST_TO_DEVICE;
        aclError ae = aclrtMemcpyAsync(
            static_cast<char *>(dst_buf) + off,
            dev->slot_cap - off,
            reinterpret_cast<const void *>(static_cast<uintptr_t>(base)),
            run_len,
            kind,
            dev->copy_stream);
        if (ae != ACL_SUCCESS) {
            fprintf(
                stderr,
                "[HCCL_KV] send memcpy[%d] len=%zu kind=%d err=%d\n",
                i,
                run_len,
                static_cast<int>(kind),
                static_cast<int>(ae));
            return -static_cast<int>(ae) - 1000;
        }
        off += run_len;
        copies++;
    }
    *out_bytes = off;
    if (out_copies) {
        *out_copies += copies;
    }
    return 0;
}

static inline int enqueue_unpack_coalesced(
    HcclKvDevice *dev,
    const void *src_buf,
    const uint64_t *ptrs,
    const uint64_t *lens,
    int start,
    int end,
    int *out_copies) {
    size_t off = 0;
    int copies = 0;
    for (int i = start; i < end; i++) {
        uint64_t base = ptrs[i];
        size_t run_len = static_cast<size_t>(lens[i]);
        bool hbm = is_hbm_ptr(base);
        while (i + 1 < end &&
               ptrs[i + 1] == base + run_len &&
               is_hbm_ptr(ptrs[i + 1]) == hbm) {
            run_len += static_cast<size_t>(lens[i + 1]);
            i++;
        }
        aclrtMemcpyKind kind = hbm ? ACL_MEMCPY_DEVICE_TO_DEVICE : ACL_MEMCPY_DEVICE_TO_HOST;
        aclError ae = aclrtMemcpyAsync(
            reinterpret_cast<void *>(static_cast<uintptr_t>(base)),
            run_len,
            static_cast<const char *>(src_buf) + off,
            run_len,
            kind,
            dev->copy_stream);
        if (ae != ACL_SUCCESS) {
            fprintf(
                stderr,
                "[HCCL_KV] recv memcpy[%d] len=%zu kind=%d err=%d\n",
                i,
                run_len,
                static_cast<int>(kind),
                static_cast<int>(ae));
            return -static_cast<int>(ae) - 3000;
        }
        off += run_len;
        copies++;
    }
    if (out_copies) {
        *out_copies += copies;
    }
    return 0;
}

extern "C" {

void *hccl_kv_device_init(int device_id, size_t stage_bytes) {
    aclError ae = aclrtSetDevice(device_id);
    if (ae != ACL_SUCCESS) {
        fprintf(stderr, "[HCCL_KV] aclrtSetDevice(%d) failed: %d\n", device_id, static_cast<int>(ae));
        return nullptr;
    }
    auto *dev = static_cast<HcclKvDevice *>(calloc(1, sizeof(HcclKvDevice)));
    if (!dev) {
        return nullptr;
    }
    dev->device_id = device_id;
    // Split total staging budget into 2 equal double-buffer slots for copy/HCCL overlap.
    size_t slot = stage_bytes / 2;
    if (slot < 1024 * 1024) {
        slot = stage_bytes;
    }
    dev->slot_cap = slot;
    ae = aclrtCreateStream(&dev->copy_stream);
    if (ae != ACL_SUCCESS) {
        fprintf(stderr, "[HCCL_KV] aclrtCreateStream(copy) failed: %d\n", static_cast<int>(ae));
        free(dev);
        return nullptr;
    }
    ae = aclrtCreateStream(&dev->hccl_stream);
    if (ae != ACL_SUCCESS) {
        fprintf(stderr, "[HCCL_KV] aclrtCreateStream(hccl) failed: %d\n", static_cast<int>(ae));
        aclrtDestroyStream(dev->copy_stream);
        free(dev);
        return nullptr;
    }
    for (int i = 0; i < 2; i++) {
        if (aclrtMalloc(&dev->stage_buf[i], slot, ACL_MEM_MALLOC_HUGE_FIRST) != ACL_SUCCESS ||
            aclrtCreateEvent(&dev->copy_done[i]) != ACL_SUCCESS ||
            aclrtCreateEvent(&dev->hccl_done[i]) != ACL_SUCCESS) {
            fprintf(stderr, "[HCCL_KV] staging slot %d init (%zu B) failed\n", i, slot);
            for (int j = 0; j <= i; j++) {
                if (dev->stage_buf[j]) aclrtFree(dev->stage_buf[j]);
                if (dev->copy_done[j]) aclrtDestroyEvent(dev->copy_done[j]);
                if (dev->hccl_done[j]) aclrtDestroyEvent(dev->hccl_done[j]);
            }
            aclrtDestroyStream(dev->hccl_stream);
            aclrtDestroyStream(dev->copy_stream);
            free(dev);
            return nullptr;
        }
    }
    return dev;
}

void hccl_kv_device_destroy(void *vdev) {
    if (!vdev) {
        return;
    }
    auto *dev = static_cast<HcclKvDevice *>(vdev);
    aclrtSetDevice(dev->device_id);
    for (int i = 0; i < 2; i++) {
        if (dev->stage_buf[i]) aclrtFree(dev->stage_buf[i]);
        if (dev->copy_done[i]) aclrtDestroyEvent(dev->copy_done[i]);
        if (dev->hccl_done[i]) aclrtDestroyEvent(dev->hccl_done[i]);
    }
    if (dev->hccl_stream) aclrtDestroyStream(dev->hccl_stream);
    if (dev->copy_stream) aclrtDestroyStream(dev->copy_stream);
    free(dev);
}

int hccl_kv_get_root_info(int device_id, void *out_buf, int *out_size) {
    if (!out_buf || !out_size || *out_size < static_cast<int>(sizeof(HcclRootInfo))) {
        return -1;
    }
    aclrtSetDevice(device_id);
    HcclRootInfo info;
    memset(&info, 0, sizeof(info));
    HcclResult r = HcclGetRootInfo(&info);
    if (r != HCCL_SUCCESS) {
        fprintf(stderr, "[HCCL_KV] HcclGetRootInfo failed: %d\n", static_cast<int>(r));
        return static_cast<int>(r);
    }
    memcpy(out_buf, &info, sizeof(info));
    *out_size = static_cast<int>(sizeof(info));
    return 0;
}

void *hccl_kv_peer_init(void *vdev, int my_rank, const void *root_info_buf) {
    if (!vdev || !root_info_buf || (my_rank != 0 && my_rank != 1)) {
        return nullptr;
    }
    auto *dev = static_cast<HcclKvDevice *>(vdev);
    aclrtSetDevice(dev->device_id);
    auto *peer = static_cast<HcclKvPeer *>(calloc(1, sizeof(HcclKvPeer)));
    if (!peer) {
        return nullptr;
    }
    peer->dev = dev;
    peer->peer_rank = 1 - my_rank;
    HcclRootInfo info;
    memcpy(&info, root_info_buf, sizeof(info));
    HcclResult r = HcclCommInitRootInfo(2, &info, static_cast<uint32_t>(my_rank), &peer->comm);
    if (r != HCCL_SUCCESS) {
        fprintf(stderr, "[HCCL_KV] HcclCommInitRootInfo(rank=%d) failed: %d\n", my_rank, static_cast<int>(r));
        free(peer);
        return nullptr;
    }
    return peer;
}

void hccl_kv_peer_destroy(void *vpeer) {
    if (!vpeer) {
        return;
    }
    auto *peer = static_cast<HcclKvPeer *>(vpeer);
    if (peer->comm) {
        aclrtSetDevice(peer->dev->device_id);
        HcclCommDestroy(peer->comm);
    }
    free(peer);
}

int hccl_kv_send_slabs(
    void *vpeer,
    const uint64_t *ptrs,
    const uint64_t *lens,
    const int32_t *slab_counts,
    int num_slabs,
    int *out_copies) {
    auto *peer = static_cast<HcclKvPeer *>(vpeer);
    HcclKvDevice *dev = peer->dev;
    aclrtSetDevice(dev->device_id);
    if (out_copies) {
        *out_copies = 0;
    }
    int idx = 0;
    int err = 0;
    for (int k = 0; k < num_slabs; k++) {
        int cnt = slab_counts[k];
        int b = k & 1;
        if (k >= 2) {
            aclError ae = aclrtStreamWaitEvent(dev->copy_stream, dev->hccl_done[b]);
            if (ae != ACL_SUCCESS) {
                err = -static_cast<int>(ae) - 1100;
                break;
            }
        }
        size_t bytes = 0;
        err = enqueue_pack_coalesced(dev, dev->stage_buf[b], ptrs, lens, idx, idx + cnt, &bytes, out_copies);
        if (err != 0) {
            break;
        }
        aclError ae = aclrtRecordEvent(dev->copy_done[b], dev->copy_stream);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 1200;
            break;
        }
        ae = aclrtStreamWaitEvent(dev->hccl_stream, dev->copy_done[b]);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 1300;
            break;
        }
        if (bytes > 0) {
            HcclResult r = HcclSend(
                dev->stage_buf[b],
                bytes,
                HCCL_DATA_TYPE_INT8,
                static_cast<uint32_t>(peer->peer_rank),
                peer->comm,
                dev->hccl_stream);
            if (r != HCCL_SUCCESS) {
                fprintf(stderr, "[HCCL_KV] HcclSend(%zu B) failed: %d\n", bytes, static_cast<int>(r));
                err = static_cast<int>(r);
                break;
            }
        }
        ae = aclrtRecordEvent(dev->hccl_done[b], dev->hccl_stream);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 1400;
            break;
        }
        idx += cnt;
    }
    aclError sa = aclrtSynchronizeStream(dev->hccl_stream);
    if (err != 0) {
        aclrtSynchronizeStream(dev->copy_stream);
        return err;
    }
    return (sa == ACL_SUCCESS) ? 0 : -static_cast<int>(sa) - 2000;
}

int hccl_kv_recv_slabs(
    void *vpeer,
    const uint64_t *ptrs,
    const uint64_t *lens,
    const int32_t *slab_counts,
    int num_slabs,
    int *out_copies) {
    auto *peer = static_cast<HcclKvPeer *>(vpeer);
    HcclKvDevice *dev = peer->dev;
    aclrtSetDevice(dev->device_id);
    if (out_copies) {
        *out_copies = 0;
    }
    int idx = 0;
    int err = 0;
    for (int k = 0; k < num_slabs; k++) {
        int cnt = slab_counts[k];
        int b = k & 1;
        size_t bytes = 0;
        for (int i = idx; i < idx + cnt; i++) {
            bytes += static_cast<size_t>(lens[i]);
        }
        if (bytes > dev->slot_cap) {
            err = -9002;
            break;
        }
        if (k >= 2) {
            aclError ae = aclrtStreamWaitEvent(dev->hccl_stream, dev->copy_done[b]);
            if (ae != ACL_SUCCESS) {
                err = -static_cast<int>(ae) - 3100;
                break;
            }
        }
        if (bytes > 0) {
            HcclResult r = HcclRecv(
                dev->stage_buf[b],
                bytes,
                HCCL_DATA_TYPE_INT8,
                static_cast<uint32_t>(peer->peer_rank),
                peer->comm,
                dev->hccl_stream);
            if (r != HCCL_SUCCESS) {
                fprintf(stderr, "[HCCL_KV] HcclRecv(%zu B) failed: %d\n", bytes, static_cast<int>(r));
                err = static_cast<int>(r);
                break;
            }
        }
        aclError ae = aclrtRecordEvent(dev->hccl_done[b], dev->hccl_stream);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 3200;
            break;
        }
        ae = aclrtStreamWaitEvent(dev->copy_stream, dev->hccl_done[b]);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 3300;
            break;
        }
        err = enqueue_unpack_coalesced(dev, dev->stage_buf[b], ptrs, lens, idx, idx + cnt, out_copies);
        if (err != 0) {
            break;
        }
        ae = aclrtRecordEvent(dev->copy_done[b], dev->copy_stream);
        if (ae != ACL_SUCCESS) {
            err = -static_cast<int>(ae) - 3400;
            break;
        }
        idx += cnt;
    }
    aclError sa = aclrtSynchronizeStream(dev->copy_stream);
    if (err != 0) {
        aclrtSynchronizeStream(dev->hccl_stream);
        return err;
    }
    return (sa == ACL_SUCCESS) ? 0 : -static_cast<int>(sa) - 4000;
}

int hccl_kv_send_batch(void *vpeer, const uint64_t *ptrs, const uint64_t *lens, int n) {
    int32_t cnt = n;
    return hccl_kv_send_slabs(vpeer, ptrs, lens, &cnt, 1, nullptr);
}

int hccl_kv_recv_batch(void *vpeer, const uint64_t *ptrs, const uint64_t *lens, int n) {
    int32_t cnt = n;
    return hccl_kv_recv_slabs(vpeer, ptrs, lens, &cnt, 1, nullptr);
}

}  // extern "C"
