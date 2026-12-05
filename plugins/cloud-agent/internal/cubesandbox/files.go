package cubesandbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
	"path"
	"strings"
	"time"
)

type fileRequest struct {
	Operation string `json:"operation"`
	Path      string `json:"path"`
	Data      []byte `json:"data,omitempty"`
}
type fileResponse struct {
	Files []File `json:"files"`
	Data  []byte `json:"data"`
	Error string `json:"error"`
}

func (c *Client) fileOperation(ctx context.Context, s Scope, id string, r fileRequest) (fileResponse, error) {
	clean := path.Clean(r.Path)
	if clean != "/workspace" && !strings.HasPrefix(clean, "/workspace/") {
		return fileResponse{}, errors.New("file path must be inside /workspace")
	}
	if len(r.Data) > 4*1024*1024 {
		return fileResponse{}, errors.New("file write exceeds 4 MiB limit")
	}
	r.Path = strings.TrimPrefix(strings.TrimPrefix(clean, "/workspace"), "/")
	done := c.tracked(id)
	defer done()
	sb, err := c.connect(ctx, s, id)
	if err != nil {
		return fileResponse{}, err
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return fileResponse{}, err
	}
	if r.Operation == "write" {
		var nonce [16]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			return fileResponse{}, err
		}
		stage := ".cloud-payload-" + hex.EncodeToString(nonce[:])
		// File content uses the public SDK's binary file transport, avoiding
		// Linux's per-argv size limit in Process.Start's bash -c command.
		if err = sb.Files().Write(ctx, "/tmp/"+stage, payload); err != nil {
			return fileResponse{}, fmt.Errorf("stage file payload: %w", err)
		}
		digest := sha256.Sum256(payload)
		payload, err = json.Marshal(struct {
			Stage  string `json:"stage"`
			SHA256 string `json:"sha256"`
		}{stage, hex.EncodeToString(digest[:])})
		if err != nil {
			return fileResponse{}, err
		}
	}
	script := fmt.Sprintf(atomicFiles, base64.StdEncoding.EncodeToString(payload))
	script, err = c.workspaceScript(ctx, s, id, script)
	if err != nil {
		return fileResponse{}, err
	}
	out, err := sb.Commands().Run(ctx, "python3 -c "+shellQuote(script), sdk.CommandOptions{Timeout: 15 * time.Second})
	if err != nil {
		return fileResponse{}, err
	}
	if out.ExitCode != 0 {
		return fileResponse{}, errors.New("sandbox file operation failed")
	}
	var response fileResponse
	if err = json.Unmarshal([]byte(out.Stdout), &response); err != nil {
		return response, fmt.Errorf("decode file response: %w", err)
	}
	if response.Error != "" {
		return response, errors.New(response.Error)
	}
	return response, nil
}
func (c *Client) Files(ctx context.Context, s Scope, id, p string) ([]File, error) {
	r, e := c.fileOperation(ctx, s, id, fileRequest{Operation: "list", Path: p})
	return r.Files, e
}
func (c *Client) ReadFile(ctx context.Context, s Scope, id, p string) ([]byte, error) {
	r, e := c.fileOperation(ctx, s, id, fileRequest{Operation: "read", Path: p})
	return r.Data, e
}
func (c *Client) WriteFile(ctx context.Context, s Scope, id, p string, data []byte) error {
	_, e := c.fileOperation(ctx, s, id, fileRequest{Operation: "write", Path: p, Data: data})
	return e
}

// Every path component is opened relative to an already held directory fd and
// refuses symlinks. Validation and I/O occur in the same envd command RPC; no
// check-then-files-RPC race exists. Writes replace one directory entry atomically.
const atomicFiles = `import base64,hashlib,json,os,re,stat,uuid
r=json.loads(base64.b64decode('%s'));fds=[];tmp=None
try:
    flags=os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW|os.O_CLOEXEC
    fd=os.open('/',flags);fds.append(fd)
    for part in ['root','.openclaw','workspace']:
        fd=os.open(part,flags,dir_fd=fd);fds.append(fd)
    if 'stage' in r:
        if re.fullmatch(r'\.cloud-payload-[0-9a-f]{32}',r['stage']) is None:raise ValueError('invalid payload stage')
        stage_dir=os.open('/tmp',flags);fds.append(stage_dir)
        stage_fd=os.open(r['stage'],os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK|os.O_CLOEXEC,dir_fd=stage_dir);fds.append(stage_fd)
        info=os.fstat(stage_fd)
        if not stat.S_ISREG(info.st_mode) or info.st_nlink!=1 or info.st_size>6291456:raise ValueError('invalid staged payload')
        with os.fdopen(os.dup(stage_fd),'rb') as stream:payload=stream.read(6291457)
        if len(payload)>6291456 or hashlib.sha256(payload).hexdigest()!=r['sha256']:raise ValueError('staged payload digest mismatch')
        os.unlink(r['stage'],dir_fd=stage_dir)
        r=json.loads(payload)
    parts=r['path'].split('/') if r['path'] else []
    if any(p in ('','.','..') for p in parts):raise ValueError('invalid workspace path')
    operation=r['operation']
    directories=parts if operation=='list' else parts[:-1]
    for part in directories:
        fd=os.open(part,flags,dir_fd=fd);fds.append(fd)
    if operation=='list':
        files=[]
        with os.scandir(fd) as entries:
            for entry in entries:
                if len(files)>=1000:raise ValueError('directory exceeds 1000 entries')
                info=os.stat(entry.name,dir_fd=fd,follow_symlinks=False)
                if stat.S_ISLNK(info.st_mode):continue
                files.append({'Path':'/workspace/'+('/'.join(parts)+'/' if parts else '')+entry.name,'Name':entry.name,'Size':info.st_size,'IsDir':stat.S_ISDIR(info.st_mode)})
        print(json.dumps({'files':files}))
    elif operation=='read':
        if not parts:raise ValueError('file path required')
        f=os.open(parts[-1],os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK|os.O_CLOEXEC,dir_fd=fd);fds.append(f)
        info=os.fstat(f)
        if not stat.S_ISREG(info.st_mode) or info.st_nlink!=1:raise ValueError('only regular unlinked workspace files are allowed')
        if info.st_size>8388608:raise ValueError('file exceeds 8 MiB read limit')
        with os.fdopen(os.dup(f),'rb') as stream:data=stream.read(8388609)
        if len(data)>8388608:raise ValueError('file exceeds 8 MiB read limit')
        print(json.dumps({'data':base64.b64encode(data).decode()}))
    elif operation=='write':
        if not parts:raise ValueError('file path required')
        data=base64.b64decode(r.get('data',''))
        if len(data)>4194304:raise ValueError('file exceeds 4 MiB write limit')
        tmp='.cloud-write-'+uuid.uuid4().hex
        f=os.open(tmp,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW|os.O_CLOEXEC,0o600,dir_fd=fd)
        with os.fdopen(f,'wb') as stream:stream.write(data);stream.flush();os.fsync(stream.fileno())
        os.rename(tmp,parts[-1],src_dir_fd=fd,dst_dir_fd=fd);tmp=None;os.fsync(fd)
        print('{}')
    else:raise ValueError('unknown file operation')
except (OSError,ValueError) as error:
    print(json.dumps({'error':'workspace file access rejected: '+str(error)}))
finally:
    if tmp is not None:
        try:os.unlink(tmp,dir_fd=fd)
        except OSError:pass
    for fd in reversed(fds):os.close(fd)
`
