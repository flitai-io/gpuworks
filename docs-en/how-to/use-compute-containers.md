# Use Compute Containers: Create and Connect

This page shows how to create a compute container and connect to it over SSH, with VS Code or in a browser. For what a container, a data volume and an image each keep, see [Compute Containers](../explanation/compute-containers.md).

## Open Nodes and Entries (Administrators)

No node is open by default. Go to **Settings → Compute containers**:

1. Under **Open nodes and quotas**, choose the open nodes and set how many GPUs and containers one person may have.
2. When you open the first nodes, open the **Connection entries** as offered. Without an entry, users only have the web terminal of the console.
   - **SSH entry**: one port for all containers, `2222` by default.
   - **HTTP port entry**: each web service in a container takes one port, `20000-20099` by default. With a wildcard DNS record, host names can be used instead.
   - **TCP port entry**: only when users have to connect to a database or the like in a container directly; off by default. Whoever reaches the address can connect.
3. Allow these ports in the firewall.

To make the images users save available on every node, enter a repository such as `registry.example.com/team/saved` under **Image registry**, save it, choose **Add credential** and enter an account with the right to push. **Test login** then checks the user name and password, not the right to push. This is the same credential as under **Settings → Online pulls → Credentials**: a host has one, for pulls and pushes. The platform neither creates the repository nor removes images from it.

See the [configuration reference](../reference/configuration.md#算力容器的-ssh-网关) for every way to write the entries.

## Create a Container

1. Under **Compute containers → SSH keys**, add your public key: the line in `~/.ssh/id_ed25519.pub` on your machine. If there is none, run `ssh-keygen -t ed25519` first.
2. On the **Containers** tab choose **New container** and fill in the name, image, GPU model and count. A count of 0 uses the CPU only.
3. Choose a data volume. It is mounted at `/workspace` and stays when the container is deleted, so keep files you need for long there.
4. Choose the keys that can sign in to this container over SSH. A single key is chosen already. Without a key you can still create the container and use the web terminal.
5. Choose what to **Run at start**. SSH and the web terminal work whichever you choose:
   - **Run nothing**: log in and start what you need. Choose this for development.
   - **Run a command**: **Start command** first shows the image's own (`ENTRYPOINT` and `CMD`), for example the Jupyter it comes with. Leave or clear it to run the image as it is. Once changed, `/bin/sh` runs it, and it can have several lines.
6. Add a port for each service in the container that you want to reach from a browser.
7. Choose **Create and start**. A node without the image pulls it first; the list and the details show how far the download is. When not enough GPUs are free, wait in the queue or take one of the other models and counts offered.

When the program ends, the container and SSH stay available, and the details show the exit code.

To change the GPUs, CPU or memory later, stop the container and choose **Start with other hardware**.

## Connect over SSH

The platform runs its own SSH server in every container. The image does not need sshd.

While the container is **Running**, copy the command under **Ways in** in its details and run it on your machine:

```bash
ssh -J gw@gpu.example.com:2222 root@cc-0123456789ab
```

A login sees the variables set in the console.

Only keys added to this container can sign in. To add or change them, choose **Change my keys** under **Ways in**; it takes effect at once, without a restart. A key newly added to your account does not enter existing containers.

An administrator who wants to sign in to somebody else's container over SSH adds their own key with the same button. The owner sees there whose keys the container has.

The login is `root` by default. For another user, the image has to have that user, and you fill in **SSH user** when you create the container. When the image itself runs as a user other than root, every login is that user.

## Connect with VS Code

1. Install the **Remote - SSH** extension.
2. Copy the SSH configuration from the container's details to `~/.ssh/config` on your machine.
3. Run **Remote-SSH: Connect to Host** in VS Code and choose the container's ID.

`scp`, `sftp`, `rsync` and port forwarding use the same configuration, for example `scp model.bin cc-0123456789ab:/workspace/`. `rsync` has to be installed in the image as well.

## Open a Service in the Browser

Start the service in the container first; it may listen on `127.0.0.1` or on `0.0.0.0`. Jupyter, for example:

```bash
jupyter lab --port 8888 --allow-root
```

Add port `8888` in the container's details, then choose **Open**. Who can open it is one of:

- **Public**: everybody who knows the address. The platform does not ask for a login, so the service needs a password or token of its own.
- **Password**: whoever knows the password you set for this port, which is asked for first. Use it to show a demo to people without an account. After a new password everyone is asked again.
- **Only me**: the owner and administrators, signed in to the console.

## Connect to a Database or Another TCP Service

When the administrator has opened the TCP port entry, add the port with the protocol **TCP**. The details show a `host:port` for the service's own client. The platform does not check who connects, so the service needs a password of its own. The port is given back when the container stops, and the same one is taken again first when it starts.

Without the entry, forward the port through SSH; only you can connect then:

```bash
ssh -N -L 5432:127.0.0.1:5432 -J gw@gpu.example.com:2222 root@cc-0123456789ab
```

Then connect to `127.0.0.1:5432` on your own machine.

## Save and Reuse an Environment

After installing software choose **Save as image**: the system disk becomes an image. It does not include the data volume, and only the node that saved it holds it, so a container made from it runs there only.

When the administrator has set an **image registry**, choose **Push to registry** on the **Images** tab: every node can then start a container from the image. Whoever can read the registry can download it, so remove passwords and keys from the system disk first.

The **Images** tab lists the images you saved. Create a container from one there, or delete those you no longer need. An image that a container was made from cannot be deleted. The copy in the registry stays after a deletion; the registry's administrator removes it.

## Move to Another Machine

A stopped container stays on its node. When that machine never has free GPUs, or you need another model, move the container:

1. Stop it and choose **Move to another node** in its details.
2. Choose the GPU model, the count and the node. When the platform chooses the node, it prefers one with free GPUs.
3. Choose **Start the move**. The platform makes a container on that node, copies the files and then starts it; without free GPUs it waits in the queue.

The old container and its files are kept. Delete the old container and data volume yourself once the new one works.

Until the copy is done, both machines have to be online, and the old container can be neither started nor deleted. A copy that fails loses no files: choose **Start** on the new container to try again, or delete it to give up the move.

After a move these are different:

- The container ID and the SSH command are new, so update `~/.ssh/config`.
- Ports have new addresses; their access passwords stay.
- There is one more saved image, which the new container was made from. It counts towards the limit on saved images.

## When You Cannot Connect

| What you see | What to check |
|---|---|
| No SSH command in the container's details | Whether the container is **Running**. If the details say the site offers no SSH login, ask an administrator to open the SSH entry |
| The entry times out | Run `nc -vz <entry host> 2222` on your machine; if it fails, check the firewall |
| The entry refuses the key | Whether the key was added to **your own** account, and `ssh -v` uses its private key |
| `this key was not added to the container` | The key is in your account but not on this container: choose **Change my keys** under **Ways in** |
| The entry accepts, the container does not answer | Whether the container is **Running**; look for errors of the SSH server in **Logs** |
| The container refuses the login | Whether the user in the command exists in the image |
| The program's exit code is 137 | It was killed, most likely for going over the container's memory limit; stop the container and start it with more memory |
| A page does not open | Whether the service has started, and listens on the port you added |

## Use Docker in a Container (Administrators)

This takes a privileged container. Read about the risk under [Privileged Containers](../explanation/compute-containers.md#特权容器), then:

1. Set `allow_container_host_access: true` in `server.yaml` and restart the server.
2. Turn on **Allow containers to access the host** under **Settings → Network & Security → Security**.
3. Choose the allowed nodes under **Settings → Compute containers → Privileged containers**.
4. Create a container with **Privileged container** on, the image `docker:27-dind`, **Run a command** under **Run at start**, and a new data volume on local storage.

Another image works too: install Docker in it and run `dockerd`.

When the container first starts, the platform writes the `/etc/docker/daemon.json` in it: addresses from `100.127.0.0/16`, outside 172.16.0.0/12; the node's DNS servers; and images and containers in the `.docker-data` directory of the data volume. A file the image already has, or that you changed, stays as it is, and the addresses are then yours to set. Without a data volume, or with one that is a directory on NFS, Docker's data stays on the system disk, where it can be slow or fail to run.

The images, the named volumes and the containers with `--restart always` inside are still there after a stop and start, and after a move.

## Keep Docker off Your Network's Addresses

By default Docker gives new networks addresses from `172.17.0.0` to `172.31.255.255`. If your site uses these addresses too, a new Docker network can cut a node off. The platform chooses the network of compute containers itself, so they are not affected; other Docker networks on the node, such as those `docker compose` creates, still carry this risk.

Run **Diagnose** in the node's details. When it finds an overlap it gives a setting to copy, such as:

```json
{"default-address-pools": [{"base": "100.64.0.0/18", "size": 24}]}
```

Merge it into `/etc/docker/daemon.json` on the node and restart Docker. The restart stops containers unless `live-restore` is on. Existing networks move to the new addresses only when they are created again. The platform does not change Docker's settings.

## Show a container its own CPU and memory

In a container `free` and `top` show the memory and CPUs of the whole machine. The limits apply all the same; they are just not visible, and a warning icon beside the node in the container's details says so. To show the container's own figures, install lxcfs on the node and have it take the CPU limit into account:

```bash
sudo apt install -y lxcfs
sudo mkdir -p /etc/systemd/system/lxcfs.service.d
printf '[Service]\nExecStart=\nExecStart=/usr/bin/lxcfs --enable-cfs -l /var/lib/lxcfs\n' | sudo tee /etc/systemd/system/lxcfs.service.d/enable-cfs.conf
sudo systemctl daemon-reload
sudo systemctl restart lxcfs
```

Running containers show their own figures a few seconds later. They need no restart, and GPUWorks needs no setting. The node needs Linux 5.2 or later. `nproc` still shows the machine's cores: give the number of threads yourself to a program that starts one per core.

With Docker on the systemd cgroup driver, `systemctl daemon-reload` can take the GPUs away from running containers. Run it while nothing is working.

<!-- translation-source-sha256: 2477092d61076e9f93803ed606d99615169d399519efcadcd18843793e505aff # Use Compute Containers: Create and Connect -->

<!-- translation-source-sha256: 0c2d3a85edf86d592fa230d1214b97e7ef3beb26a45b211a7ffc82efff66fee8 ## Open Nodes and Entries (Administrators) -->

<!-- translation-source-sha256: 1f8ff3650bc94e4d7e96225457f018576f473e6e9adadc624573511f9898dddd ## Create a Container -->

<!-- translation-source-sha256: 5d34ec4571432bc3415d0ae94cf1cc37a7ff70dab319e56e81eab50f62ce07f8 ## Connect over SSH -->

<!-- translation-source-sha256: 176115fbdecfc30b17e1608aade8c27986161f4f9d17436299a8f27d80a3b8d8 ## Connect with VS Code -->

<!-- translation-source-sha256: 5b37e0de716d51129ff053d1252fccc2208a9e5a113ba0ab0d6dee2b7cf3ca9f ## Open a Service in the Browser -->

<!-- translation-source-sha256: c3fb94121e92bd0d9bd1230ab847b3ce6a0512afcdb38b98787db9032d71cd3c ## Connect to a Database or Another TCP Service -->

<!-- translation-source-sha256: fb7f1747de2dd3a852700273b1ff14c99906c1fe0c77baed81e7f0b4c78e402a ## Save and Reuse an Environment -->

<!-- translation-source-sha256: 4fb20c8a6eb8c4619cf43b890ec6377e0bc712172d7e9a810aedb8071e2e750c ## Move to Another Machine -->

<!-- translation-source-sha256: 6c66aad49ba862f7b9f644c906989bbf54178dde80cb0f5115df8686d38703fc ## When You Cannot Connect -->

<!-- translation-source-sha256: 0b521129865829d02c1a9d09c08a0e9e8a4785f47cc55a10ca221147d140b1f8 ## Use Docker in a Container (Administrators) -->

<!-- translation-source-sha256: b26a0a2f762b259221956fe2f248f0370174fc4072c7b688c3a9ccfc95ee815b ## Keep Docker off Your Network's Addresses -->

<!-- translation-source-sha256: 5436d5066e5bfefe4c4314e88c27bebd967f45585879e8eab8ac88ebd5657b58 ## Show a container its own CPU and memory -->
