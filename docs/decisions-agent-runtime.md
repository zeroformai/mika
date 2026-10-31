# 运行边界

选用方案 A：Go 控制面和容器内 Go agent，各是一个静态二进制。网页是手写 HTML、CSS、JS，由控制面直接托管。

决定性理由：任务进程和镜像一起变轻，后端仍然只有一种语言。模型往返时间不受这层选择影响。

## 已经定下的边界

- 单人，本机 Windows + Docker Desktop，Linux 容器。
- 每个任务一个可复用容器。工具为 bash、read_file、write_file、edit_file、search、list_dir，以及按需读取存档结果的 read_tool_result。edit_file 做精确字符串定点替换，search 在工作区里做正则搜索，减少整文件重写和大范围读取。
- 浏览器只打开 `http://127.0.0.1:8765`。上游 API 密钥留在宿主机 `.env`。
- 容器通过 `host.docker.internal` 访问 `8766` 上的模型转发，并携带一次性任务 token。页面端口绑在本机回环地址时，容器到不了它，所以转发单独监听。
- 工作区在 `data/tasks/<id>/workspace`。删除任务会停掉容器，目录保留。
- 容器不挂 Docker socket，去掉全部 capabilities，根文件系统只读，内存约 1GB，PID 上限 256。
- shell 仍可访问外网。命令环境里没有任务 token，也没有上游密钥。
