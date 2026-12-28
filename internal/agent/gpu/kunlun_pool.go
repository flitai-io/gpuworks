package gpu

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

var (
	errPoolOccupied = errors.New("physical card or virtual function is in use")
	errPoolRejected = errors.New("VF pool transition rejected before write")
)

// Alternate host roots support observation only. Never let a container
// inspecting a mounted host write the local namespace's sysfs.
func (p *KunlunProber) vfPoolHostAllowed() bool {
	if p == nil || p.hostRoot != "" || CLIsOnHost() {
		return false
	}
	host := accelerator.HostRuntime{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if p.platform != nil {
		host = p.platform()
	}
	return host.OS == "linux" && host.Arch == "amd64"
}

func (p *KunlunProber) VFPoolSupported(driver string) bool {
	if !p.vfPoolHostAllowed() {
		return false
	}
	host := accelerator.HostRuntime{OS: runtime.GOOS, Arch: runtime.GOARCH, Driver: driver}
	if p.platform != nil {
		host = p.platform()
		host.Driver = driver
	}
	return accelerator.NativeVFRuntimeMismatch(p.Vendor(), host) == nil
}

// Never retry a write or undo a partial change: the kernel may already have
// published devices. A successful reply requires a new driver inventory.
func (p *KunlunProber) ChangeVFPool(ctx context.Context, req proto.VFPoolChange, busy func(string) bool) (proto.VFPoolResult, error) {
	if !p.vfPoolHostAllowed() {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolUnsupported, Message: "VF pool requires direct host access"}
	}
	req.BDF = accelerator.NormalizeBDF(req.BDF)
	if !req.Valid() || !kunlunBDF.MatchString(req.BDF) || busy == nil {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolInvalid, Message: "invalid VF transition or missing occupancy check"}
	}
	err := p.changePool(ctx, req, busy, p.writeVFCount)
	if err == nil {
		p.refreshSeenAfterVFPool(ctx)
		return proto.VFPoolResult{Verified: true}, nil
	}
	if errors.Is(err, errPoolOccupied) {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolBusy, Message: err.Error()}
	}
	if errors.Is(err, errPoolRejected) {
		return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolInvalid, Message: err.Error()}
	}
	p.refreshSeenAfterVFPool(ctx)
	slog.Warn("VF pool change not verified", "pf", req.BDF, "from", *req.From, "to", *req.To, "error", err)
	return proto.VFPoolResult{}, &proto.RPCError{Code: proto.ErrorVFPoolUnverified, Message: "driver did not confirm the VF layout"}
}

func (p *KunlunProber) invalidateCLI() {
	if p.command != nil {
		return
	}
	if exe, err := p.executable(); err == nil {
		InvalidateVendorCLI(exe)
	}
}

func (p *KunlunProber) refreshSeenAfterVFPool(ctx context.Context) {
	p.invalidateCLI()
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = p.probeFresh(refreshCtx)
}

func (p *KunlunProber) writeVFCount(bdf string, count int) error {
	bdf = accelerator.NormalizeBDF(bdf)
	if !p.vfPoolHostAllowed() || !kunlunBDF.MatchString(bdf) {
		return &proto.RPCError{Code: proto.ErrorVFPoolUnsupported, Message: "refusing non-host VF write"}
	}
	f, err := os.OpenFile("/sys/bus/pci/devices/"+bdf+"/sriov_numvfs", os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(strconv.Itoa(count) + "\n")
	closeErr := f.Close()
	p.invalidateCLI()
	return errors.Join(err, closeErr)
}

func (p *KunlunProber) changePool(ctx context.Context, req proto.VFPoolChange, busy func(string) bool, write func(string, int) error) error {
	req.BDF = accelerator.NormalizeBDF(req.BDF)
	if !req.Valid() || !kunlunBDF.MatchString(req.BDF) {
		return fmt.Errorf("%w: invalid VF transition", errPoolRejected)
	}
	if err := p.checkPool(ctx, req, *req.From, busy); err != nil {
		if errors.Is(err, errPoolOccupied) {
			return err
		}
		return fmt.Errorf("%w: %w", errPoolRejected, err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", errPoolRejected, err)
	}
	if err := write(req.BDF, *req.To); err != nil {
		return err
	}
	for {
		err := p.checkPool(ctx, req, *req.To, nil)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("post-change inventory: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (p *KunlunProber) checkPool(ctx context.Context, req proto.VFPoolChange, count int, busy func(string) bool) error {
	inv, err := p.inventoryWithFreshness(ctx, true)
	if err != nil {
		return err
	}
	if inv.Attached != len(inv.Cards) {
		return errors.New("incomplete XPU inventory")
	}
	rows := make(map[string]kunlunCard, len(inv.Cards))
	for _, row := range inv.Cards {
		rows[row.BDF] = row
	}
	pf := rows[req.BDF]
	if pf.invalid != "" || pf.UUID != req.UUID || !slices.Contains(accelerator.NativeVFCounts(p.Vendor(), pf.Name, pf.Arch, kunlunMemoryBytes(pf.Total)), max(*req.From, *req.To)) {
		return errors.New("physical card identity changed")
	}
	base := "/sys/bus/pci/devices/" + pf.BDF
	v, ve := p.read(base + "/vendor")
	d, de := p.read(base + "/device")
	if ve != nil || de != nil || !accelerator.KunlunOAMPFPCIIdentity(string(v), string(d)) {
		return errors.New("unsupported PF identity")
	}
	if _, err := p.kunlunLinkedSlot(pf.BDF, "physfn"); !errors.Is(err, os.ErrNotExist) {
		return errors.New("expected a physical function")
	}
	actual, err := p.kunlunVFCount(pf.BDF)
	if err != nil || actual != count {
		return fmt.Errorf("expected %d virtual functions, read %d (%v)", count, actual, err)
	}
	if count == 0 {
		if _, err := p.kunlunLinkedSlot(pf.BDF, "virtfn0"); !errors.Is(err, os.ErrNotExist) {
			return errors.New("VF link still present or unreadable")
		}
	}
	if busy != nil && count == 0 {
		raw, err := p.read(base + "/sriov_totalvfs")
		maximum, e := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || e != nil || maximum < *req.To || len(inv.Cards)+*req.To > 32 || pf.healthCode() != "" {
			return errors.New("PF cannot host the requested pool")
		}
	}
	if err := p.checkPoolDevice(pf, false, busy); err != nil {
		return err
	}
	delete(rows, pf.BDF)
	for i := range count {
		slot, err := p.kunlunLinkedSlot(pf.BDF, "virtfn"+strconv.Itoa(i))
		if err != nil {
			return err
		}
		vf, ok := rows[slot]
		if !ok || vf.invalid != "" {
			return fmt.Errorf("missing or ambiguous VF %s", slot)
		}
		parent, err := p.kunlunVFParent(vf, inv)
		if err != nil || parent != pf.BDF {
			return fmt.Errorf("wrong parent or capacity at %s (%v)", slot, err)
		}
		child := "/sys/bus/pci/devices/" + slot
		vendor, vendorErr := p.read(child + "/vendor")
		device, deviceErr := p.read(child + "/device")
		if vendorErr != nil || deviceErr != nil || !accelerator.KunlunOAMVFPCIIdentity(string(vendor), string(device), string(v), string(d)) {
			return fmt.Errorf("unsupported VF identity at %s", slot)
		}
		if err := p.checkPoolDevice(vf, true, busy); err != nil {
			return err
		}
		delete(rows, slot)
	}
	return nil
}

func (p *KunlunProber) checkPoolDevice(row kunlunCard, vf bool, busy func(string) bool) error {
	minor, err := strconv.Atoi(row.Minor)
	if err != nil {
		return err
	}
	if _, err := p.verifyKunlunDevice(row.BDF, minor, vf); err != nil {
		return err
	}
	if busy != nil {
		used, ok := kunlunValue(row.Used, "MiB")
		if !ok || used != 0 || len(row.Processes) > 0 || busy(accelerator.CardIdent(row.UUID, row.BDF)) {
			return errPoolOccupied
		}
	}
	return nil
}
