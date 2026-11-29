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
	"io"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
)

type attachmentRequest struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Stage  string `json:"stage"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

func attachmentTarget(target string) (string, string, error) {
	parts := strings.Split(target, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "workspace" || parts[2] != "uploads" || path.Clean(target) != target {
		return "", "", errors.New("attachment target must be /workspace/uploads/<id>/<name>")
	}
	if !lowerDigest(parts[3]) || !utf8.ValidString(parts[4]) || len(parts[4]) > 240 || strings.TrimSpace(parts[4]) == "" || parts[4] == "." || parts[4] == ".." || strings.ContainsAny(parts[4], "\\/") {
		return "", "", errors.New("invalid attachment identity or filename")
	}
	for _, r := range parts[4] {
		if unicode.IsControl(r) {
			return "", "", errors.New("attachment filename contains control characters")
		}
	}
	return parts[3], parts[4], nil
}
func lowerDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (c *Client) WriteAttachment(ctx context.Context, scope Scope, id, target string, reader io.Reader, size int64, digest string) error {
	if err := validate(scope); err != nil {
		return err
	}
	if id == "" {
		return errors.New("attachment sandbox identity required")
	}
	uploadID, name, err := attachmentTarget(target)
	if err != nil {
		return err
	}
	if reader == nil || size < 0 || size > MaxAttachmentBytes || !lowerDigest(digest) {
		return errors.New("invalid attachment size or digest")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(reader, size+1))
	if err != nil {
		return err
	}
	actual := sha256.Sum256(data)
	if int64(len(data)) != size || hex.EncodeToString(actual[:]) != digest {
		return errors.New("attachment bytes do not match declared size and digest")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	done := c.tracked(id)
	defer done()
	sandbox, err := c.connect(ctx, scope, id)
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := ".cloud-attachment-" + hex.EncodeToString(nonce[:])
	if err = sandbox.Files().Write(ctx, "/tmp/"+stage, data); err != nil {
		return fmt.Errorf("stage attachment binary payload: %w", err)
	}
	request := attachmentRequest{ID: uploadID, Name: name, Stage: stage, Size: size, SHA256: digest}
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	script := fmt.Sprintf(installAttachment, base64.StdEncoding.EncodeToString(payload))
	script, err = c.workspaceScript(ctx, scope, id, script)
	if err != nil {
		return err
	}
	out, err := sandbox.Commands().Run(ctx, "python3 -c "+shellQuote(script), sdk.CommandOptions{Timeout: 60 * time.Second})
	if err != nil {
		return fmt.Errorf("attachment installation outcome unknown; retry same identity and digest: %w", err)
	}
	if out.ExitCode != 0 {
		return errors.New("attachment installer exited without confirmation")
	}
	var response struct {
		Error     string `json:"error"`
		Installed bool   `json:"installed"`
	}
	if err = json.Unmarshal([]byte(out.Stdout), &response); err != nil {
		return fmt.Errorf("decode attachment confirmation: %w", err)
	}
	if response.Error != "" {
		return errors.New(response.Error)
	}
	if !response.Installed {
		return errors.New("attachment installation was not confirmed")
	}
	return nil
}

// Content is streamed from the public SDK's binary stage into a fresh inode.
// Directory fds reject symlinks. linkat publishes without replacing any existing
// entry; bytes/hash are verified before publication and on idempotent retries.
const installAttachment = `import base64,hashlib,json,os,re,stat,uuid
r=json.loads(base64.b64decode('%s'));fds=[];temporary=None;destination=None;stage_dir=None
def regular(fd):
    info=os.fstat(fd)
    if not stat.S_ISREG(info.st_mode) or info.st_nlink!=1:raise ValueError('attachment must be a regular private file')
    return info
def matches(fd):
    info=regular(fd)
    if info.st_size!=r['size']:return False
    h=hashlib.sha256();total=0
    with os.fdopen(os.dup(fd),'rb') as stream:
        while True:
            chunk=stream.read(65536)
            if not chunk:break
            total+=len(chunk)
            if total>r['size']:return False
            h.update(chunk)
    return total==r['size'] and h.hexdigest()==r['sha256']
def existing():
    try:f=os.open(r['name'],os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK|os.O_CLOEXEC,dir_fd=destination)
    except FileNotFoundError:return False
    try:
        if not matches(f):raise ValueError('attachment target already exists with different content')
        return True
    finally:os.close(f)
try:
    if re.fullmatch(r'[0-9a-f]{64}',r['id']) is None or re.fullmatch(r'[0-9a-f]{64}',r['sha256']) is None:raise ValueError('invalid attachment identity')
    if not isinstance(r['size'],int) or r['size']<0 or r['size']>33554432:raise ValueError('invalid attachment size')
    name=r['name']
    if not name or len(name.encode())>240 or name in ('.','..') or '/' in name or chr(92) in name or any(ord(c)<32 or ord(c)==127 for c in name):raise ValueError('invalid attachment filename')
    if re.fullmatch(r'\.cloud-attachment-[0-9a-f]{32}',r['stage']) is None:raise ValueError('invalid attachment stage')
    flags=os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW|os.O_CLOEXEC
    fd=os.open('/',flags);fds.append(fd)
    for part in ['root','.openclaw','workspace']:
        fd=os.open(part,flags,dir_fd=fd);fds.append(fd)
    for part in ['uploads',r['id']]:
        try:os.mkdir(part,0o700,dir_fd=fd)
        except FileExistsError:pass
        os.fsync(fd)
        fd=os.open(part,flags,dir_fd=fd);fds.append(fd)
    destination=fd
    stage_dir=os.open('/tmp',flags);fds.append(stage_dir)
    stage=os.open(r['stage'],os.O_RDONLY|os.O_NOFOLLOW|os.O_NONBLOCK|os.O_CLOEXEC,dir_fd=stage_dir);fds.append(stage)
    if regular(stage).st_size!=r['size']:raise ValueError('attachment stage size mismatch')
    if not existing():
        temporary='.cloud-upload-'+uuid.uuid4().hex
        target=os.open(temporary,os.O_WRONLY|os.O_CREAT|os.O_EXCL|os.O_NOFOLLOW|os.O_CLOEXEC,0o600,dir_fd=destination)
        h=hashlib.sha256();total=0
        with os.fdopen(os.dup(stage),'rb') as source,os.fdopen(target,'wb') as output:
            while True:
                chunk=source.read(65536)
                if not chunk:break
                total+=len(chunk)
                if total>r['size']:raise ValueError('attachment stage grew during installation')
                output.write(chunk);h.update(chunk)
            if total!=r['size'] or h.hexdigest()!=r['sha256']:raise ValueError('attachment stage digest mismatch')
            output.flush();os.fsync(output.fileno())
        try:os.link(temporary,name,src_dir_fd=destination,dst_dir_fd=destination,follow_symlinks=False)
        except FileExistsError:
            if not existing():raise ValueError('attachment destination changed')
        os.unlink(temporary,dir_fd=destination);temporary=None
    os.fsync(destination)
    print(json.dumps({'installed':True}))
except (OSError,ValueError) as error:
    print(json.dumps({'error':'attachment installation rejected: '+str(error)}))
finally:
    if temporary is not None and destination is not None:
        try:os.unlink(temporary,dir_fd=destination)
        except OSError:pass
    if stage_dir is not None:
        try:os.unlink(r['stage'],dir_fd=stage_dir)
        except OSError:pass
    for fd in reversed(fds):os.close(fd)
`
