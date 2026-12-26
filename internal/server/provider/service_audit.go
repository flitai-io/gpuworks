package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/nodeaddr"
	"gpuworks.ai/gpuworks/internal/server/provision"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// AddAudited validates credentials against the vendor and stores the provider
// with its audit event in the same transaction.
func (s *Service) AddAudited(ctx context.Context, by store.Audit, kind, name string, creds Credentials) (*store.Provider, error) {
	drv, ok := s.driver(kind)
	if !ok {
		return nil, fmt.Errorf("unknown provider kind: %s", kind)
	}
	if err := drv.ValidateCredentials(ctx, creds); err != nil {
		return nil, fmt.Errorf("credential validation failed: %w", err)
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return nil, err
	}
	cipher, err := s.box.Encrypt(raw)
	if err != nil {
		return nil, err
	}
	p, err := s.store.CreateProviderAudited(ctx, by, &store.Provider{Name: name, Kind: kind, CredsCipher: cipher, State: AccountValid})
	if err != nil {
		return nil, err
	}
	authorizeBeforeCreate(ctx, s, drv, creds)
	return p, nil
}

// UpdateAudited validates and replaces a provider's credentials and records
// its audit event in the same transaction.
func (s *Service) UpdateAudited(ctx context.Context, by store.Audit, providerID uint, name string, creds Credentials) (*store.Provider, error) {
	p, err := s.store.GetProvider(providerID)
	if err != nil {
		return nil, err
	}
	drv, ok := s.driver(p.Kind)
	if !ok {
		return nil, fmt.Errorf("driver %s not registered", p.Kind)
	}
	base, err := s.creds(p)
	if err != nil {
		return nil, err
	}
	creds = mergeCredentials(base, creds)
	if err := drv.ValidateCredentials(ctx, creds); err != nil {
		return nil, fmt.Errorf("credential validation failed: %w", err)
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return nil, err
	}
	cipher, err := s.box.Encrypt(raw)
	if err != nil {
		return nil, err
	}
	updated, err := s.store.UpdateProviderAudited(ctx, by, providerID, name, cipher, AccountValid)
	if err == nil {
		s.ForgetAccount(providerID)
	}
	return updated, err
}

// SyncAudited lists the provider's instances and reconciles the stored rows
// together with the audit event in one transaction.
func (s *Service) SyncAudited(ctx context.Context, by store.Audit, providerID uint) ([]Instance, error) {
	p, err := s.store.GetProvider(providerID)
	if err != nil {
		return nil, err
	}
	drv, ok := s.driver(p.Kind)
	if !ok {
		return nil, fmt.Errorf("driver %s not registered", p.Kind)
	}
	creds, err := s.creds(p)
	if err != nil {
		return nil, err
	}
	insts, err := drv.ListInstances(ctx, creds)
	if err != nil {
		_ = s.store.SetProviderState(providerID, AccountInvalid)
		return nil, err
	}
	currency := drv.Capabilities().BillingCurrency
	for i := range insts {
		insts[i].PriceCurrency = currency
	}
	rows, err := instanceRows(providerID, insts)
	if err != nil {
		return nil, err
	}
	if err := s.store.SyncProviderInstancesAudited(ctx, by, providerID, AccountValid, rows); err != nil {
		return nil, err
	}
	return insts, nil
}

// DeleteInstanceAudited releases a cloud instance and removes its stored row
// together with the audit event in one transaction.
func (s *Service) DeleteInstanceAudited(ctx context.Context, by store.Audit, providerID uint, externalID string) error {
	_, drv, creds, err := s.driverCreds(providerID)
	if err != nil {
		return err
	}
	if err := s.refuseClusterNode(providerID, externalID); err != nil {
		return err
	}
	if err := s.refuseHPCNode(providerID, externalID); err != nil {
		return err
	}
	if err := drv.DeleteInstance(ctx, creds, externalID); err != nil {
		return err
	}
	if err := s.store.DeleteProviderInstanceAudited(ctx, by, providerID, externalID); err != nil {
		return fmt.Errorf("instance %s was released but its record was not removed: %w", externalID, err)
	}
	return nil
}

// InstallAudited installs the agent on a provider instance, creating and
// linking the pending node together with its audit event before contacting the
// instance over SSH.
func (s *Service) InstallAudited(ctx context.Context, by store.Audit, providerID uint, externalID, serverURL string, opts InstallOptions) (InstallResult, error) {
	p, drv, creds, target, err := s.installTarget(ctx, providerID, externalID)
	if err != nil {
		return InstallResult{}, err
	}
	candidates, err := SSHInstallCandidates(*target, opts.SSHConnectionID)
	if err != nil {
		if target.Power == PowerStopped {
			return InstallResult{}, stoppedInstanceError(*target)
		}
		if _, asked := drv.(InstanceGetter); asked && len(target.SSHConnections) > 0 && !hasInstallableSSH(*target) {
			err = fmt.Errorf("%w; the provider reports no direct SSH endpoint for it right now (an instance that is starting or restarting has none yet), try again shortly", err)
		}
		return InstallResult{}, err
	}

	mode := normalizeInstallConnectMode(opts.ConnectMode)
	candidates = ServerDialCandidates(candidates, mode, opts.SSHConnectionID)
	if mode == "server_dial" && !ServerDialSupported(p.Kind) {
		return InstallResult{}, fmt.Errorf("%s instances cannot be dialed by the server (they open HTTP ports only); install with the agent connecting to the server", p.Kind)
	}
	listen := normalizeServerDialListen(opts.ServerDialListen)
	if mode == "server_dial" && strings.TrimSpace(opts.ServerDialListen) == "" && p.Kind == "compshare" {
		listen = ":3389"
	}
	hostAddress := strings.TrimSpace(opts.HostAddress)
	if hostAddress == "" {
		hostAddress = strings.TrimSpace(target.PrivateIP)
		if hostAddress == "" {
			hostAddress = strings.TrimSpace(target.PublicIP)
		}
	}
	serverDialAddress := opts.ServerDialAddress
	autoPort := mode == "server_dial" && MapsServerDialPorts(drv, *target) && strings.TrimSpace(serverDialAddress) == ""
	if mode == "server_dial" && strings.TrimSpace(serverDialAddress) == "" && p.Kind == "compshare" && !autoPort {
		serverDialAddress = target.PublicIP
	}
	if mode == "server_dial" && strings.TrimSpace(serverDialAddress) == "" && !autoPort {
		serverDialAddress = hostAddress
	}
	if strings.TrimSpace(serverDialAddress) != "" {
		serverDialAddress, err = nodeaddr.Endpoint(serverDialAddress)
		if err != nil {
			return InstallResult{}, fmt.Errorf("invalid server_dial_address: %w", err)
		}
	}
	persistedDialAddress := ""
	if mode == "server_dial" && strings.TrimSpace(serverDialAddress) != "" {
		persistedDialAddress = providerServerDialAddress(*target, serverDialAddress, listen)
	}
	pending, token, err := s.store.CreateProviderInstallNodeAudited(ctx, by, store.ProviderInstallNodeOptions{
		ProviderID:        providerID,
		ExternalID:        externalID,
		Name:              target.Name,
		ConnectMode:       mode,
		ServerURL:         serverURL,
		ServerDialAddress: persistedDialAddress,
		ServerDialListen:  listen,
	})
	if err != nil {
		return InstallResult{}, fmt.Errorf("create pending node: %w", err)
	}
	access := s.prepareSSHAccess(ctx, drv, creds, externalID)
	req := InstallRequest{
		InstanceKind: target.Kind, ServerURL: serverURL, Token: token, SSHKeyPEM: opts.SSHKeyPEM,
		Password: opts.Password, PlatformKey: access.platformKey, InstancePassword: access.instancePassword,
		ConnectMode: mode, ServerDialListen: listen,
		ServerDialAddress:    serverDialAddress,
		AllowInstanceRestart: opts.AllowInstanceRestart,
		InstallDir:           strings.TrimRight(strings.TrimSpace(opts.InstallDir), "/"),
		NoSystemd:            opts.NoSystemd,
		ReadAgentBinary:      s.readAgentBinary,
	}
	var installReport InstallReport
	var selected *SSHConnection
	attempts := make([]SSHAttempt, 0, len(candidates))
	autoSelection := strings.TrimSpace(opts.SSHConnectionID) == "" || strings.TrimSpace(opts.SSHConnectionID) == "auto"
	for index := range candidates {
		candidate := candidates[index]
		req.Instance = ApplySSHConnection(*target, candidate)
		req.Connection = candidate
		if reporting, ok := drv.(ReportingDriver); ok {
			installReport, err = reporting.InstallAgentWithReport(ctx, creds, req)
		} else {
			err = drv.InstallAgent(ctx, creds, req)
		}
		attempt := SSHAttempt{ConnectionID: candidate.ID, Target: SSHConnectionTarget(candidate)}
		if err == nil {
			attempt.Status = "selected"
			attempts = append(attempts, attempt)
			selected = &candidate
			break
		}
		attempt.Status = "failed"
		attempt.Detail = err.Error()
		attempts = append(attempts, attempt)
		if !autoSelection || !IsRetryableSSHConnectionError(err) || index == len(candidates)-1 {
			break
		}
	}
	if err != nil {
		_ = s.store.DeleteNode(pending.UUID)
		via := "SSH connection " + attempts[len(attempts)-1].Target
		if last := candidates[len(attempts)-1]; !IsSSHConnection(last) {
			via = last.Type
		}
		return InstallResult{}, fmt.Errorf("install through %s: %w", via, err)
	}
	if selected != nil && IsSSHConnection(*selected) {
		secrets := installedSecrets(installReport, opts, access)
		if !secrets.Empty() || installReport.PlatformKeyAuthorized || installReport.AuthUsed == provision.AuthPlatformKey {
			host, port := selected.Host, selected.Port
			if installReport.SSHHost != "" && installReport.SSHPort != 0 {
				host, port = installReport.SSHHost, installReport.SSHPort
			}
			if _, credentialErr := s.store.SetNodeSSHCredential(pending.UUID, host, port, sshFirstNonEmpty(selected.User, "root"), secrets); credentialErr != nil {
				return InstallResult{}, fmt.Errorf("persist node SSH credential: %w", credentialErr)
			}
		}
	}
	if dir := strings.TrimSpace(installReport.InstallDir); dir != "" {
		if err := s.store.SetNodeInstallDir(pending.UUID, dir); err != nil {
			return InstallResult{}, fmt.Errorf("persist node install directory: %w", err)
		}
	}
	if autoPort {
		if installReport.ServerDialAddress == "" || installReport.ServerDialListen == "" {
			return InstallResult{}, fmt.Errorf("%s did not say where the server reaches the agent it installed", p.Kind)
		}
		listen, serverDialAddress = installReport.ServerDialListen, installReport.ServerDialAddress
		if err := s.store.SetNodeServerDialListen(pending.UUID, listen); err != nil {
			return InstallResult{}, fmt.Errorf("persist server_dial listen address: %w", err)
		}
		if err := s.store.SetNodeServerDialAddress(pending.UUID, serverDialAddress); err != nil {
			return InstallResult{}, fmt.Errorf("persist server_dial address: %w", err)
		}
	}
	result := InstallResult{
		Token: token, NodeUUID: pending.UUID, Instance: *target, ConnectMode: mode, ServerDialListen: listen,
		InstallChecks: append(access.checks, installReport.Checks...), SSHConnection: selected, SSHAttempts: attempts,
	}
	if mode == "server_dial" {
		address := hostAddress
		if serverDialAddress != "" {
			address = serverDialAddress
		}
		result.ServerDialAddress = providerServerDialAddress(*target, address, listen)
	}
	return result, nil
}
