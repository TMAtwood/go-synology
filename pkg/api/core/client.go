package core

import (
	"context"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/synology-community/go-synology/pkg/api"
	"github.com/synology-community/go-synology/pkg/api/core/methods"
	"github.com/synology-community/go-synology/pkg/util/form"
)

type Client struct {
	client api.Api
}

// TaskFind implements Api.
func (c *Client) TaskFind(ctx context.Context, name string) (*TaskResult, error) {
	tasks, err := c.TaskList(ctx, ListTaskRequest{})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(tasks.Tasks, func(t TaskResult) bool {
		return t.Name == name
	})
	if i < 0 {
		return nil, TaskNotFoundError{}
	}
	return &tasks.Tasks[i], nil
}

// ContentLength implements Api.
func (c *Client) ContentLength(ctx context.Context, url string) (int64, error) {
	resp, err := c.client.Client().Head(url)
	if err != nil {
		return int64(0), err
	}
	return resp.ContentLength, nil
}

// SystemInfo implements CoreApi.
func (c Client) SystemInfo(ctx context.Context) (*SystemInfoResponse, error) {
	return api.Post[SystemInfoResponse, api.Request](c.client, ctx, nil, methods.SystemInfo)
}

func (c Client) PackageInstallCheck(
	ctx context.Context,
	req PackageInstallCheckRequest,
) (*PackageInstallCheckResponse, error) {
	return api.Get[PackageInstallCheckResponse](
		c.client,
		ctx,
		&req,
		methods.PackageInstallationCheck,
	)
}

// PackageList implements CoreApi.
func (c Client) PackageList(ctx context.Context) (*PackageListResponse, error) {
	return api.Get[PackageListResponse](c.client, ctx, &PackageListRequest{
		Additional: []string{
			"description",
			"description_enu",
			"dependent_packages",
			"beta",
			"distributor",
			"distributor_url",
			"maintainer",
			"maintainer_url",
			"dsm_apps",
			"dsm_app_page",
			"dsm_app_launch_name",
			"report_beta_url",
			"support_center",
			"startable",
			"installed_info",
			"support_url",
			"is_uninstall_pages",
			"install_type",
			"autoupdate",
			"silent_upgrade",
			"installing_progress",
			"ctl_uninstall",
			"updated_at",
			"status",
			"url",
			"available_operation",
			"install_type",
		},
	}, methods.PackageList)
}

func (c Client) PackageFind(ctx context.Context, name string) (*Package, error) {
	for i := 0; i < 2; i++ {
		var req PackageServerListRequest
		if i == 0 {
			req.LoadOthers = false
		} else {
			req.LoadOthers = true
		}
		resp, err := c.PackageServerList(ctx, req)
		if err != nil {
			return nil, err
		}

		ii := slices.IndexFunc(resp.Packages, func(p Package) bool {
			return p.Package == name
		})
		if ii != -1 {
			return &resp.Packages[ii], nil
		}
	}
	return nil, fmt.Errorf("package %s not found", name)
}

func (c Client) PackageServerList(
	ctx context.Context,
	req PackageServerListRequest,
) (*PackageServerListResponse, error) {
	return api.Get[PackageServerListResponse](c.client, ctx, &req, methods.PackageServerList)
}

func (c Client) PackageGet(ctx context.Context, id string) (*PackageGetResponse, error) {
	return api.Get[PackageGetResponse](c.client, ctx, &PackageGetRequest{
		ID: id,
		Additional: []string{
			"description",
			"description_enu",
			"dependent_packages",
			"beta",
			"distributor",
			"distributor_url",
			"maintainer",
			"maintainer_url",
			"dsm_apps",
			"dsm_app_page",
			"dsm_app_launch_name",
			"report_beta_url",
			"support_center",
			"startable",
			"installed_info",
			"support_url",
			"is_uninstall_pages",
			"install_type",
			"autoupdate",
			"silent_upgrade",
			"installing_progress",
			"ctl_uninstall",
			"updated_at",
			"status",
			"url",
			"available_operation",
			"install_type",
		},
	}, methods.PackageGet)
}

func (c Client) PackageUninstallCompound(ctx context.Context, name string) error {
	p, err := c.PackageGet(ctx, name)
	if err != nil {
		return err
	}

	dsmApps := p.Additional.DsmApps

	_, err = c.PackageUninstall(ctx, PackageUninstallRequest{
		ID:      name,
		DSMApps: dsmApps,
		ExtraValues: UninstallExtra{
			KeepData:   true,
			DeleteData: false,
		},
	})
	if err != nil {
		return err
	}

	return nil
}

func readFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// resolveInstallVolume decides which volume a package is installed onto.
//
// The obvious source -- SYNO.Core.Package.Setting's `default_vol` -- cannot be
// relied on alone. DSM 7.3 does not return that key at all: the response
// carries `volume_count` and `volume_list` and no `default_vol`, so reading
// only that field yields "" and fails every install with "default volume
// empty" on a box with a mounted volume and terabytes free. The same response
// already carries the answer, in `volume_list`.
//
// Order:
//
//  1. An explicit VolumePath from the caller. Configuration beats inference.
//  2. `default_vol`, on the DSM versions that still return it.
//  3. The sole entry in `volume_list`. One volume is not a guess.
//
// A multi-volume NAS with no explicit choice and no default is deliberately an
// error rather than a pick. Which volume a package lands on determines where
// its data lives, DSM offers no relocation, and choosing silently for the
// operator is how ambient state turns into an outage nobody can trace back.
// The error names the candidates so the caller can choose without going to
// look them up.
func resolveInstallVolume(explicit string, s *PackageSettingGetResponse) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if s == nil {
		return "", fmt.Errorf("package settings unavailable: cannot resolve an install volume")
	}
	if s.DefaultVol != "" {
		return s.DefaultVol, nil
	}

	mounts := make([]string, 0, len(s.VolumeList))
	for _, v := range s.VolumeList {
		if v.MountPoint != "" {
			mounts = append(mounts, v.MountPoint)
		}
	}

	switch len(mounts) {
	case 0:
		return "", fmt.Errorf(
			"no install volume: DSM reported no default volume and no usable volumes. " +
				"Set VolumePath explicitly if the NAS does have one")
	case 1:
		return mounts[0], nil
	default:
		return "", fmt.Errorf(
			"ambiguous install volume: DSM reported no default and this NAS has %d volumes (%s). "+
				"Set VolumePath explicitly -- refusing to choose where a package's data lives",
			len(mounts), strings.Join(mounts, ", "))
	}
}

func (c Client) PackageInstallCompound(
	ctx context.Context,
	req PackageInstallCompoundRequest,
) error {
	if req.File != "" {
		b, err := readFile(req.File)
		if err != nil {
			return err
		}

		fileName := path.Base(req.File)

		ctx, cancel := context.WithTimeout(ctx, 120*time.Minute)
		defer cancel()

		got, err := c.PackageInstallUpload(ctx, form.File{
			Name:    fileName,
			Content: b,
		})
		if err != nil {
			return err
		}

		req.Name = got.Name
	}

	pkgSetting, err := c.PackageSettingGet(ctx, PackageSettingGetRequest{})
	if err != nil {
		return err
	}

	volumePath, err := resolveInstallVolume(req.VolumePath, pkgSetting)
	if err != nil {
		return err
	}

	dlRes, err := c.PackageInstall(ctx, PackageInstallRequest{
		Name:       req.Name,
		URL:        req.URL,
		Type:       0,
		BigInstall: false,
		FileSize:   req.Size,
	})
	if err != nil {
		return err
	}

	if dlRes.TaskID == "" {
		return fmt.Errorf("task ID empty")
	}

	status := new(PackageInstallStatusResponse)

	for retry := 0; !status.Finished; retry++ {
		status, err = c.PackageInstallStatus(ctx, PackageInstallStatusRequest{
			TaskID: dlRes.TaskID,
		})
		if err != nil {
			return err
		}

		if status.Finished {
			break
		}

		if retry > 10 {
			return fmt.Errorf("maximum retries exceeded: package install status - compound")
		}

		if !status.Finished {
			time.Sleep(2 * time.Second)
		}
	}

	path := fmt.Sprintf("%s/%s", status.TmpFolder, status.Taskid)

	_, err = c.PackageInstallCheck(ctx, PackageInstallCheckRequest{
		ID:                   req.Name,
		InstallType:          "",
		InstallOnColdStorage: false,
		BreakPkgs:            "",
		BlCheckDep:           false,
		ReplacePkgs:          "",
	})
	if err != nil {
		return err
	}

	instRes, err := c.PackageInstall(ctx, PackageInstallRequest{
		// Name:              status.Name,
		Path:              path,
		InstallRunPackage: false,
		Force:             true,
		CheckCodesign:     false,
		Type:              0,
		ExtraValues:       ExtraValues(req.ExtraValues),
		VolumePath:        volumePath,
	})
	if err != nil {
		return err
	}

	if instRes.PackageName == "" {
		return fmt.Errorf("installation package name response empty")
	}

	return nil
}

func (c Client) PackageInstallStatus(
	ctx context.Context,
	req PackageInstallStatusRequest,
) (*PackageInstallStatusResponse, error) {
	return api.Get[PackageInstallStatusResponse](
		c.client,
		ctx,
		&req,
		methods.PackageInstallationStatus,
	)
}

func (c Client) PackageSettingGet(
	ctx context.Context,
	req PackageSettingGetRequest,
) (*PackageSettingGetResponse, error) {
	return api.Get[PackageSettingGetResponse](c.client, ctx, &req, methods.PackageSettingGet)
}

func (c Client) PackageInstall(
	ctx context.Context,
	req PackageInstallRequest,
) (*PackageInstallResponse, error) {
	if req.URL != "" && req.FileSize < 1 {
		size, err := c.ContentLength(ctx, req.URL)
		if err != nil {
			return nil, err
		}
		req.FileSize = size
	}

	req.Operation = []string{"install"}

	return api.Get[PackageInstallResponse](c.client, ctx, &req, methods.PackageInstallationInstall)
}

func (c Client) PackageInstallDelete(ctx context.Context, req PackageInstallDeleteRequest) error {
	return api.Void[PackageInstallDeleteRequest](
		c.client,
		ctx,
		&req,
		methods.PackageInstallationDelete,
	)
}

func (c Client) PackageUninstall(
	ctx context.Context,
	req PackageUninstallRequest,
) (*PackageUninstallResponse, error) {
	return api.Get[PackageUninstallResponse](
		c.client,
		ctx,
		&req,
		methods.PackageUnistallationUninstall,
	)
}

// PackageStart starts an installed package.
func (c Client) PackageStart(
	ctx context.Context,
	req PackageControlRequest,
) (*PackageControlResponse, error) {
	return api.Get[PackageControlResponse](
		c.client,
		ctx,
		&req,
		methods.PackageControlStart,
	)
}

// PackageStop stops an installed package.
func (c Client) PackageStop(
	ctx context.Context,
	req PackageControlRequest,
) (*PackageControlResponse, error) {
	return api.Get[PackageControlResponse](
		c.client,
		ctx,
		&req,
		methods.PackageControlStop,
	)
}

func (c Client) PackageInstallUpload(
	ctx context.Context,
	req form.File,
) (*PackageInstallUploadResponse, error) {
	return api.PostFileWithQuery[PackageInstallUploadResponse](
		c.client,
		ctx,
		&PackageInstallUploadRequest{
			Additional: []string{
				"description",
				"maintainer",
				"distributor",
				"startable",
				"dsm_apps",
				"status",
				"install_reboot",
				"install_type",
				"install_on_cold_storage",
				"break_pkgs",
				"replace_pkgs",
			},
			File: req,
		},
		methods.PackageInstallationUpload,
	)
}

func (c Client) PackageFeedList(ctx context.Context) (*PackageFeedListResponse, error) {
	return api.List[PackageFeedListResponse](c.client, ctx, methods.PackageFeedList)
}

func (c Client) PackageFeedAdd(ctx context.Context, req PackageFeedAddRequest) error {
	return api.Void(c.client, ctx, &req, methods.PackageFeedAdd)
}

func (c Client) PackageFeedDelete(ctx context.Context, req PackageFeedDeleteRequest) error {
	return api.Void(c.client, ctx, &req, methods.PackageFeedDelete)
}

var additionalShareInfo = []string{
	"name",
	"hidden",
	"encryption",
	"is_aclmode",
	"unite_permission",
	"is_support_acl",
	"is_sync_share",
	"is_force_readonly",
	"force_readonly_reason",
	"recyclebin",
	"is_share_moving",
	"is_cluster_share",
	"is_exfat_share",
	"is_c2_share",
	"is_cold_storage_share",
	"is_missing_share",
	"is_offline_share",
	"support_snapshot",
	"share_quota",
	"enable_share_compress",
	"enable_share_cow",
	"enable_share_tiering",
	"load_worm_attr",
	"include_cold_storage_share",
	"is_cold_storage_share",
	"include_missing_share",
	"is_missing_share",
	"include_offline_share",
	"is_offline_share",
	"include_worm_share",
}

func (c Client) ShareList(ctx context.Context) (*ShareListResponse, error) {
	return api.Get[ShareListResponse](c.client, ctx, &ShareListRequest{
		ShareType:  "all",
		Additional: additionalShareInfo,
	}, methods.ShareList)
}

func (c Client) ShareGet(ctx context.Context, name string) (*ShareGetResponse, error) {
	return api.Get[ShareGetResponse](c.client, ctx, &ShareGetRequest{
		Name:       name,
		Additional: additionalShareInfo,
	}, methods.ShareGet)
}

func (c Client) ShareGetByID(ctx context.Context, id string) (*Share, error) {
	resp, err := c.ShareList(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(resp.Shares, func(s Share) bool {
		return s.UUID == id
	})
	if i < 0 {
		return nil, fmt.Errorf("share not found")
	}
	return &resp.Shares[i], nil
}

func (c Client) ShareCreate(ctx context.Context, share ShareInfo) error {
	return api.Void(c.client, ctx, &ShareCreateRequest{
		Name:      share.Name,
		ShareInfo: share,
	}, methods.ShareCreate)
}

func (c Client) ShareModify(ctx context.Context, req ShareModifyRequest) error {
	return api.Void(c.client, ctx, &req, methods.ShareModify)
}

func (c Client) ShareDelete(ctx context.Context, name string) error {
	return api.Void(c.client, ctx, &ShareDeleteRequest{
		Name: name,
	}, methods.ShareDelete)
}

// SharePermissionList lists permission rows for one share. Unlike
// SharePermissionSet, DSM accepts this called directly.
func (c Client) SharePermissionList(
	ctx context.Context,
	share string,
	userGroupType string,
) (*SharePermissionListResponse, error) {
	return api.Get[SharePermissionListResponse](c.client, ctx, &SharePermissionListRequest{
		Name:          share,
		UserGroupType: userGroupType,
	}, methods.SharePermissionList)
}

// SharePermissionSet updates permission rows for one share. perms need only
// contain the rows being changed -- see SharePermissionSetEntry.
//
// SYNO.Core.Share.Permission set returns 403 when called directly, with or
// without parameters, so this wraps it in a SYNO.Entry.Request compound
// envelope -- the only shape verified to work against the live NAS (PLAT-705).
// A compound envelope can report success:true while the wrapped sub-request
// failed, so the result is passed through api.CompoundError before this
// returns nil; do not remove that check.
func (c Client) SharePermissionSet(
	ctx context.Context,
	share string,
	userGroupType string,
	perms []SharePermissionSetEntry,
) error {
	elem := api.CompoundElement{
		API:     methods.Core_Share_Permission,
		Method:  methods.SharePermissionSet.Method,
		Version: methods.SharePermissionSet.Version,
		Params: sharePermissionSetParams{
			Name:          share,
			UserGroupType: userGroupType,
			Permissions:   perms,
		},
	}

	resp, err := api.PostCompound(c.client, ctx, []api.CompoundElement{elem}, "sequential", false)
	if err != nil {
		return err
	}
	return api.CompoundError(resp)
}

func (c Client) VolumeList(ctx context.Context) (*VolumeListResponse, error) {
	return api.Post[VolumeListResponse](c.client, ctx, &VolumeListRequest{
		Limit:    -1,
		Offset:   0,
		Location: "local",
	}, methods.VolumeList)
}

func (c Client) PasswordConfirm(
	ctx context.Context,
	password string,
) (*PasswordConfirmResponse, error) {
	return api.Post[PasswordConfirmResponse](c.client, ctx, &PasswordConfirmRequest{
		Password: password,
	}, methods.PasswordConfirm)
}

func (c *Client) RootTaskCreate(ctx context.Context, req TaskRequest) (*TaskResult, error) {
	pwtoken := req.SynoConfirmPWToken
	if pwtoken == "" {
		res, err := c.PasswordConfirm(ctx, c.client.Password())
		if err != nil {
			return nil, err
		}
		pwtoken = res.SynoConfirmPWToken
	}

	req.SynoConfirmPWToken = pwtoken

	return api.Post[TaskResult](c.client, ctx, &req, methods.RootTaskCreate)
}

func (c *Client) RootTaskUpdate(ctx context.Context, req TaskRequest) (*TaskResult, error) {
	pwtoken := req.SynoConfirmPWToken
	if pwtoken == "" {
		res, err := c.PasswordConfirm(ctx, c.client.Password())
		if err != nil {
			return nil, err
		}
		pwtoken = res.SynoConfirmPWToken
	}

	req.SynoConfirmPWToken = pwtoken

	return api.Post[TaskResult](c.client, ctx, &req, methods.RootTaskUpdate)
}

func (c *Client) RootEventCreate(ctx context.Context, req EventRequest) (*EventResult, error) {
	pwtoken := req.SynoConfirmPWToken
	if pwtoken == "" {
		res, err := c.PasswordConfirm(ctx, c.client.Password())
		if err != nil {
			return nil, err
		}
		pwtoken = res.SynoConfirmPWToken
	}

	req.SynoConfirmPWToken = pwtoken

	return api.Post[EventResult](c.client, ctx, &req, methods.RootEventCreate)
}

func (c *Client) RootEventUpdate(ctx context.Context, req EventRequest) (*EventResult, error) {
	pwtoken := req.SynoConfirmPWToken
	if pwtoken == "" {
		res, err := c.PasswordConfirm(ctx, c.client.Password())
		if err != nil {
			return nil, err
		}
		pwtoken = res.SynoConfirmPWToken
	}

	req.SynoConfirmPWToken = pwtoken

	return api.Post[EventResult](c.client, ctx, &req, methods.RootEventUpdate)
}

func (c *Client) RootEventDelete(ctx context.Context, req EventRequest) error {
	return api.Void(c.client, ctx, &req, methods.RootEventDelete)
}

func (c *Client) EventCreate(ctx context.Context, req EventRequest) (*EventResult, error) {
	return api.Post[EventResult](c.client, ctx, &req, methods.EventCreate)
}

func (c *Client) EventUpdate(ctx context.Context, req EventRequest) (*EventResult, error) {
	return api.Post[EventResult](c.client, ctx, &req, methods.EventUpdate)
}

func (c *Client) EventDelete(ctx context.Context, req EventRequest) error {
	return api.Void(c.client, ctx, &req, methods.EventDelete)
}

func (c *Client) EventRun(ctx context.Context, name string) error {
	return api.Void(c.client, ctx, &EventRunRequest{
		Name: name,
	}, methods.EventRun)
}

func (c *Client) EventGet(ctx context.Context, name string) (*EventRequest, error) {
	return api.Get[EventRequest](c.client, ctx, &EventRequest{
		Name: name,
	}, methods.EventGet)
}

func (c *Client) TaskCreate(ctx context.Context, req TaskRequest) (*TaskResult, error) {
	return api.Post[TaskResult](c.client, ctx, &req, methods.TaskCreate)
}

func (c *Client) TaskUpdate(ctx context.Context, req TaskRequest) (*TaskResult, error) {
	return api.Post[TaskResult](c.client, ctx, &req, methods.TaskUpdate)
}

func (c *Client) TaskDelete(ctx context.Context, ids ...int64) error {
	tasks := make([]TaskRef, len(ids))
	for i, id := range ids {
		tasks[i] = TaskRef{ID: id}
	}
	return api.Void(c.client, ctx, &TaskDeleteRequest{Tasks: tasks}, methods.TaskDelete)
}

func (c *Client) TaskGet(ctx context.Context, id int64) (*TaskResult, error) {
	return api.Get[TaskResult](c.client, ctx, &TaskGetRequest{
		ID: id,
	}, methods.TaskGet)
}

func (c *Client) TaskList(ctx context.Context, req ListTaskRequest) (*ListTaskResponse, error) {
	return api.Get[ListTaskResponse](c.client, ctx, &req, methods.TaskList)
}

func (c *Client) TaskRun(ctx context.Context, ids ...int64) error {
	tasks := make([]TaskRef, len(ids))
	for i, id := range ids {
		tasks[i] = TaskRef{ID: id}
	}
	return api.Void(c.client, ctx, &TaskRunRequest{
		Tasks: tasks,
	}, methods.TaskRun)
}

func (c *Client) UserList(ctx context.Context) (*UserListResponse, error) {
	return api.Get[UserListResponse](c.client, ctx, &UserListRequest{
		Additional: []string{"uid", "email", "description", "expired"},
	}, methods.UserList)
}

func (c *Client) NetworkGet(ctx context.Context) (*NetworkConfig, error) {
	return api.List[NetworkConfig](c.client, ctx, methods.NetworkGet)
}

// FirewallGet returns enable_firewall + active profile_name.
func (c *Client) FirewallGet(ctx context.Context) (*FirewallGetResponse, error) {
	return api.Get[FirewallGetResponse, api.Request](c.client, ctx, nil, methods.FirewallGet)
}

// FirewallSet updates enable_firewall + active profile_name.
// Note: some DSM service accounts receive error 114 on this call; Profile.set/Apply still work.
func (c *Client) FirewallSet(ctx context.Context, req FirewallSetRequest) error {
	return api.PostVoid(c.client, ctx, &req, methods.FirewallSet)
}

// FirewallConfGet returns enable_port_check.
func (c *Client) FirewallConfGet(ctx context.Context) (*FirewallConfGetResponse, error) {
	return api.Get[FirewallConfGetResponse, api.Request](
		c.client,
		ctx,
		nil,
		methods.FirewallConfGet,
	)
}

// FirewallConfSet updates enable_port_check.
func (c *Client) FirewallConfSet(ctx context.Context, req FirewallConfSetRequest) error {
	return api.PostVoid(c.client, ctx, &req, methods.FirewallConfSet)
}

// FirewallAdapterList returns adapter names DSM accepts for rules.
func (c *Client) FirewallAdapterList(ctx context.Context) (*FirewallAdapterListResponse, error) {
	return api.Get[FirewallAdapterListResponse, api.Request](
		c.client,
		ctx,
		nil,
		methods.FirewallAdapterList,
	)
}

// FirewallProfileList returns profile names.
func (c *Client) FirewallProfileList(ctx context.Context) (*FirewallProfileListResponse, error) {
	return api.Get[FirewallProfileListResponse, api.Request](
		c.client,
		ctx,
		nil,
		methods.FirewallProfileList,
	)
}

// FirewallProfileGet returns one profile (name + per-adapter rules).
func (c *Client) FirewallProfileGet(ctx context.Context, name string) (*FirewallProfile, error) {
	return api.Post[FirewallProfile](c.client, ctx, &FirewallProfileGetRequest{
		Name: name,
	}, methods.FirewallProfileGet)
}

// FirewallProfileSet saves a profile document. Not live until FirewallProfileApply.
// profile_applying=false matches the DSM UI (true errors 117 on DSM 7.x).
func (c *Client) FirewallProfileSet(
	ctx context.Context,
	profile FirewallProfile,
	applying bool,
) error {
	return api.PostVoid(c.client, ctx, &FirewallProfileSetRequest{
		Profile:         profile,
		ProfileApplying: applying,
	}, methods.FirewallProfileSet)
}

// FirewallProfileDelete removes a profile by name.
func (c *Client) FirewallProfileDelete(ctx context.Context, name string) error {
	return api.PostVoid(c.client, ctx, &FirewallProfileDeleteRequest{
		Name: name,
	}, methods.FirewallProfileDelete)
}

// FirewallProfileApply commits a saved profile to live nftables (two-phase Apply).
func (c *Client) FirewallProfileApply(ctx context.Context, name string) error {
	started, err := api.Post[FirewallProfileApplyStartResponse](
		c.client,
		ctx,
		&FirewallProfileApplyStartRequest{
			Name:            name,
			ProfileApplying: false,
		},
		methods.FirewallProfileApplyStart,
	)
	if err != nil {
		return err
	}
	if started == nil || started.TaskID == "" {
		return fmt.Errorf("firewall profile apply: empty task_id")
	}
	defer func() {
		_ = api.PostVoid[api.Request](c.client, ctx, nil, methods.FirewallProfileApplyStop)
	}()

	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st, err := api.Post[FirewallProfileApplyStatusResponse](
			c.client,
			ctx,
			&FirewallProfileApplyStatusRequest{TaskID: started.TaskID},
			methods.FirewallProfileApplyStatus,
		)
		if err != nil {
			return err
		}
		if st != nil && st.Finish {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("firewall profile apply timed out (task=%s)", started.TaskID)
}

// FirewallRulesLoad returns the Rules.load view for an adapter (diagnostic / alternate schema).
func (c *Client) FirewallRulesLoad(
	ctx context.Context,
	adapter string,
) (*FirewallRulesLoadResponse, error) {
	return api.Post[FirewallRulesLoadResponse](c.client, ctx, &FirewallRulesLoadRequest{
		Adapter: adapter,
	}, methods.FirewallRulesLoad)
}

// UserCreate creates a new user.
func (c *Client) UserCreate(
	ctx context.Context,
	req UserCreateRequest,
) (*UserCreateResponse, error) {
	return api.Post[UserCreateResponse](c.client, ctx, &req, methods.UserCreate)
}

// UserModify modifies an existing user.
func (c *Client) UserModify(
	ctx context.Context,
	req UserModifyRequest,
) (*UserModifyResponse, error) {
	return api.Post[UserModifyResponse](c.client, ctx, &req, methods.UserModify)
}

// UserDelete deletes a user.
func (c *Client) UserDelete(ctx context.Context, req UserDeleteRequest) error {
	return api.PostVoid(c.client, ctx, &req, methods.UserDelete)
}

// GroupList lists all groups.
func (c *Client) GroupList(ctx context.Context) (*GroupListResponse, error) {
	return api.Get[GroupListResponse](c.client, ctx, &GroupListRequest{
		Additional: []string{"name", "description", "gid"},
	}, methods.GroupList)
}

// GroupCreate creates a new group.
func (c *Client) GroupCreate(
	ctx context.Context,
	req GroupCreateRequest,
) (*GroupCreateResponse, error) {
	return api.Post[GroupCreateResponse](c.client, ctx, &req, methods.GroupCreate)
}

// GroupModify modifies an existing group.
func (c *Client) GroupModify(
	ctx context.Context,
	req GroupModifyRequest,
) (*GroupModifyResponse, error) {
	return api.Post[GroupModifyResponse](c.client, ctx, &req, methods.GroupModify)
}

// GroupDelete deletes a group.
func (c *Client) GroupDelete(ctx context.Context, req GroupDeleteRequest) error {
	return api.PostVoid(c.client, ctx, &req, methods.GroupDelete)
}

// List reverse proxies.
func (c *Client) ReverseProxyList(ctx context.Context) (*ReverseProxyListResponse, error) {
	return api.Post[ReverseProxyListResponse](
		c.client,
		ctx,
		&ReverseProxyListRequest{},
		methods.ReverseProxyList,
	)
}

// ReverseProxyCreate creates a new reverse proxy entry in login portal.
func (c *Client) ReverseProxyCreate(
	ctx context.Context,
	req ReverseProxyCreateRequest,
) (*ReverseProxyCreateResponse, error) {
	return api.Post[ReverseProxyCreateResponse](c.client, ctx, &req, methods.ReverseProxyCreate)
}

// ReverseProxyModify modifies an existing reverse proxy entry.
func (c *Client) ReverseProxyModify(
	ctx context.Context,
	req ReverseProxyModifyRequest,
) (*ReverseProxyModifyResponse, error) {
	return api.Post[ReverseProxyModifyResponse](c.client, ctx, &req, methods.ReverseProxyModify)
}

// ReverseProxyDelete deletes an exisiting reverse proxy entry.
func (c *Client) ReverseProxyDelete(
	ctx context.Context,
	req ReverseProxyDeleteRequest,
) (*ReverseProxyDeleteResponse, error) {
	return api.Post[ReverseProxyDeleteResponse](c.client, ctx, &req, methods.ReverseProxyDelete)
}

func New(client api.Api) Api {
	return &Client{client: client}
}
