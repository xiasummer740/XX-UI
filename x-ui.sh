#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
blue='\033[0;34m'
yellow='\033[0;33m'
plain='\033[0m'

#Add some basic function here
function LOGD() {
    echo -e "${yellow}[调试] $* ${plain}"
}

function LOGE() {
    echo -e "${red}[错误] $* ${plain}"
}

function LOGI() {
    echo -e "${green}[信息] $* ${plain}"
}

function LOGW() {
    echo -e "${yellow}[警告] $* ${plain}"
}

# Port helpers: detect listener and owning process (best effort)
is_port_in_use() {
    local port="$1"
    if command -v ss >/dev/null 2>&1; then
        ss -ltn 2>/dev/null | awk -v p=":${port}$" '$4 ~ p {found=1} END {exit !found}'
        return
    fi
    if command -v netstat >/dev/null 2>&1; then
        netstat -lnt 2>/dev/null | awk -v p=":${port} " '$4 ~ p {found=1} END {exit !found}'
        return
    fi
    if command -v lsof >/dev/null 2>&1; then
        lsof -nP -iTCP:${port} -sTCP:LISTEN >/dev/null 2>&1 && return 0
    fi
    return 1
}

# Simple helpers for domain/IP validation
is_ipv4() {
    [[ "$1" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] && return 0 || return 1
}
is_ipv6() {
    [[ "$1" =~ : ]] && return 0 || return 1
}
is_ip() {
    is_ipv4 "$1" || is_ipv6 "$1"
}
is_domain() {
    [[ "$1" =~ ^([A-Za-z0-9](-*[A-Za-z0-9])*\.)+(xn--[a-z0-9]{2,}|[A-Za-z]{2,})$ ]] && return 0 || return 1
}

# check root
[[ $EUID -ne 0 ]] && LOGE "错误：必须以 root 用户运行本脚本！
" && exit 1

# Check OS and set release variable
if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    echo "检测系统版本失败，请联系作者！" >&2
    exit 1
fi
echo "当前系统发行版：$release"

os_version=""
os_version=$(grep "^VERSION_ID" /etc/os-release | cut -d '=' -f2 | tr -d '"' | tr -d '.')

# Declare Variables
xui_folder="${XUI_MAIN_FOLDER:=/usr/local/x-ui}"
xui_service="${XUI_SERVICE:=/etc/systemd/system}"
log_folder="${XUI_LOG_FOLDER:=/var/log/x-ui}"
mkdir -p "${log_folder}"
iplimit_log_path="${log_folder}/3xipl.log"
iplimit_banned_log_path="${log_folder}/3xipl-banned.log"

confirm() {
    if [[ $# > 1 ]]; then
        echo && read -rp "$1 [默认 $2]: " temp
        if [[ "${temp}" == "" ]]; then
            temp=$2
        fi
    else
        read -rp "$1 [y/n，输 y 确认]: " temp
    fi
    if [[ "${temp}" == "y" || "${temp}" == "Y" ]]; then
        return 0
    else
        return 1
    fi
}

confirm_restart() {
    confirm "重启面板（注意：重启面板会同时重启 xray）" "y"
    if [[ $? == 0 ]]; then
        restart
    else
        show_menu
    fi
}

before_show_menu() {
    echo && echo -n -e "${yellow}按回车返回主菜单: ${plain}" && read -r temp
    show_menu
}

install() {
    bash <(curl -Ls https://raw.githubusercontent.com/xiasummer740/XX-UI/main/install.sh)
    if [[ $? == 0 ]]; then
        if [[ $# == 0 ]]; then
            start
        else
            start 0
        fi
    fi
}

update() {
    confirm "此操作将更新所有 XX-UI 组件到最新版本，数据不会丢失。是否继续？" "y"
    if [[ $? != 0 ]]; then
        LOGE "Cancelled"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 0
    fi
    bash <(curl -Ls https://raw.githubusercontent.com/xiasummer740/XX-UI/main/update.sh)
    if [[ $? == 0 ]]; then
        LOGI "更新完成，面板已自动重启 "
        before_show_menu
    fi
}

update_menu() {
    echo -e "${yellow}正在更新菜单${plain}"
    confirm "此操作将更新菜单到最新版本。" "y"
    if [[ $? != 0 ]]; then
        LOGE "Cancelled"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 0
    fi

    local tmp_script="/usr/bin/x-ui.tmp.$$"
    if ! curl -fLRo "$tmp_script" https://raw.githubusercontent.com/xiasummer740/XX-UI/main/x-ui.sh; then
        rm -f "$tmp_script"
        echo -e "${red}菜单更新失败。${plain}"
        return 1
    fi
    chmod +x "$tmp_script"
    mv -f "$tmp_script" /usr/bin/x-ui
    [[ -f "${xui_folder}/x-ui.sh" ]] && chmod +x "${xui_folder}/x-ui.sh"
    echo -e "${green}菜单更新成功。${plain}"
    exit 0
}

legacy_version() {
    echo -n "请输入面板版本号（例如 2.4.0）: "
    read -r tag_version

    if [ -z "$tag_version" ]; then
        echo "面板版本号不能为空，正在退出。"
        exit 1
    fi
    # 校验版本号格式，避免用户输入被拼进 URL/命令后执行
    if ! [[ "$tag_version" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
        echo "版本号格式不正确（示例：2.14.68），正在退出。"
        exit 1
    fi

    echo "正在下载并安装面板版本 $tag_version..."
    bash <(curl -Ls "https://raw.githubusercontent.com/xiasummer740/XX-UI/v$tag_version/install.sh") "v$tag_version"
}

# Function to handle the deletion of the script file
delete_script() {
    rm "$0" # Remove the script file itself
    exit 1
}

uninstall() {
    confirm "确定要卸载面板吗？Xray 也将被卸载！" "n"
    if [[ $? != 0 ]]; then
        if [[ $# == 0 ]]; then
            show_menu
        fi
        return 0
    fi

    if [[ $release == "alpine" ]]; then
        rc-service x-ui stop
        rc-update del x-ui
        rm /etc/init.d/x-ui -f
    else
        systemctl stop x-ui
        systemctl disable x-ui
        rm ${xui_service}/x-ui.service -f
        systemctl daemon-reload
        systemctl reset-failed
    fi

    rm /etc/x-ui/ -rf
    rm ${xui_folder}/ -rf

    echo ""
    echo -e "Uninstalled Successfully.\n"
    echo "如需重新安装本面板，请使用以下命令："
    echo -e "${green}bash <(curl -Ls https://raw.githubusercontent.com/xiasummer740/XX-UI/main/install.sh)${plain}"
    echo ""
    # Trap the SIGTERM signal
    trap delete_script SIGTERM
    delete_script
}

reset_user() {
    confirm "确定要重置面板的用户名和密码吗？" "n"
    if [[ $? != 0 ]]; then
        if [[ $# == 0 ]]; then
            show_menu
        fi
        return 0
    fi
    
    read -rp "请设置登录用户名（默认随机生成）: " config_account
    [[ -z $config_account ]] && config_account=$(gen_random_string 10)
    read -rp "请设置登录密码（默认随机生成）: " config_password
    [[ -z $config_password ]] && config_password=$(gen_random_string 18)

    read -rp "是否关闭当前已配置的两步验证？(y/n): " twoFactorConfirm
    if [[ $twoFactorConfirm != "y" && $twoFactorConfirm != "Y" ]]; then
        ${xui_folder}/x-ui setting -username "${config_account}" -password "${config_password}" -resetTwoFactor false >/dev/null 2>&1
    else
        ${xui_folder}/x-ui setting -username "${config_account}" -password "${config_password}" -resetTwoFactor true >/dev/null 2>&1
        echo -e "两步验证已关闭。"
    fi
    
    echo -e "面板登录用户名已重置为：${green} ${config_account} ${plain}"
    echo -e "面板登录密码已重置为：${green} ${config_password} ${plain}"
    echo -e "${green} 请使用新的用户名和密码登录面板，务必牢记！ ${plain}"
    confirm_restart
}

gen_random_string() {
    local length="$1"
    openssl rand -base64 $(( length * 2 )) \
        | tr -dc 'a-zA-Z0-9' \
        | head -c "$length"
}

reset_webbasepath() {
    echo -e "${yellow}正在重置面板访问路径${plain}"

    read -rp "确定要重置面板访问路径吗？(y/n): " confirm
    if [[ $confirm != "y" && $confirm != "Y" ]]; then
        echo -e "${yellow}Operation canceled.${plain}"
        return
    fi

    config_webBasePath=$(gen_random_string 18)

    # Apply the new web base path setting
    ${xui_folder}/x-ui setting -webBasePath "${config_webBasePath}" >/dev/null 2>&1

    echo -e "面板访问路径已重置为：${green}${config_webBasePath}${plain}"
    echo -e "${green}请使用新的访问路径进入面板。${plain}"
    restart
}

reset_config() {
    confirm "确定要重置面板的全部设置吗？（账号数据不会丢失，用户名和密码不变）" "n"
    if [[ $? != 0 ]]; then
        if [[ $# == 0 ]]; then
            show_menu
        fi
        return 0
    fi
    ${xui_folder}/x-ui setting -reset
    echo -e "面板全部设置已恢复默认。"
    restart
}

check_config() {
    local info=$(${xui_folder}/x-ui setting -show true)
    if [[ $? != 0 ]]; then
        LOGE "读取当前设置失败，请查看日志"
        show_menu
        return
    fi
    LOGI "${info}"

    local existing_webBasePath=$(echo "$info" | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')
    local existing_port=$(echo "$info" | grep -Eo '(port|端口): .+' | awk '{print $2}')
    local existing_cert=$(${xui_folder}/x-ui setting -getCert true | grep 'cert:' | awk -F': ' '{print $2}' | tr -d '[:space:]')
    local server_ip=$(curl -s --max-time 3 https://api.ipify.org)
    if [ -z "$server_ip" ]; then
        server_ip=$(curl -s --max-time 3 https://4.ident.me)
    fi

    if [[ -n "$existing_cert" ]]; then
        local domain=$(basename "$(dirname "$existing_cert")")

        if [[ "$domain" =~ ^[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$ ]]; then
            echo -e "${green}访问地址: https://${domain}:${existing_port}${existing_webBasePath}${plain}"
        else
            echo -e "${green}访问地址: https://${server_ip}:${existing_port}${existing_webBasePath}${plain}"
        fi
    else
        echo -e "${red}⚠ 警告：尚未配置 SSL 证书！${plain}"
        echo -e "${yellow}可以为你的 IP 申请 Let's Encrypt 证书（约 6 天有效期，自动续期）。${plain}"
        read -rp "现在就为 IP 申请 SSL 证书吗？[y/N]: " gen_ssl
        if [[ "$gen_ssl" == "y" || "$gen_ssl" == "Y" ]]; then
            stop >/dev/null 2>&1
            ssl_cert_issue_for_ip
            if [[ $? -eq 0 ]]; then
                echo -e "${green}访问地址: https://${server_ip}:${existing_port}${existing_webBasePath}${plain}"
                # ssl_cert_issue_for_ip already restarts the panel, but ensure it's running
                start >/dev/null 2>&1
            else
                LOGE "IP 证书配置失败。"
                echo -e "${yellow}可通过第 19 项（SSL 证书管理）重试。${plain}"
                start >/dev/null 2>&1
            fi
        else
            echo -e "${yellow}访问地址: http://${server_ip}:${existing_port}${existing_webBasePath}${plain}"
            echo -e "${yellow}为了安全，请使用第 19 项（SSL 证书管理）配置证书${plain}"
        fi
    fi
}

set_port() {
    echo -n "请输入端口号 [1-65535]: "
    read -r port
    if [[ -z "${port}" ]]; then
        LOGD "Cancelled"
        before_show_menu
    else
        ${xui_folder}/x-ui setting -port ${port}
        echo -e "端口已设置，请立即重启面板，然后用新端口 ${green}${port}${plain} 访问面板"
        confirm_restart
    fi
}

start() {
    check_status
    if [[ $? == 0 ]]; then
        echo ""
        LOGI "面板正在运行，无需重复启动；如需重启请选择重启"
    else
        if [[ $release == "alpine" ]]; then
            rc-service x-ui start
        else
            systemctl start x-ui
        fi
        sleep 2
        check_status
        if [[ $? == 0 ]]; then
            LOGI "x-ui Started Successfully"
        else
            LOGE "面板启动失败，可能是启动耗时超过两秒，请稍后查看日志"
        fi
    fi

    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

stop() {
    check_status
    if [[ $? == 1 ]]; then
        echo ""
        LOGI "面板已停止，无需重复停止！"
    else
        if [[ $release == "alpine" ]]; then
            rc-service x-ui stop
        else
            systemctl stop x-ui
        fi
        sleep 2
        check_status
        if [[ $? == 1 ]]; then
            LOGI "x-ui 与 xray 已成功停止"
        else
            LOGE "面板停止失败，可能停止耗时超过两秒，请稍后查看日志"
        fi
    fi

    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

restart() {
    if [[ $release == "alpine" ]]; then
        rc-service x-ui restart
    else
        systemctl restart x-ui
    fi
    sleep 2
    check_status
    if [[ $? == 0 ]]; then
        LOGI "x-ui 与 xray 已成功重启"
    else
        LOGE "面板重启失败，可能是启动耗时超过两秒，请稍后查看日志"
    fi
    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

restart_xray() {
    systemctl reload x-ui
    LOGI "xray-core 重启信号已发送，请查看日志确认 xray 是否重启成功"
    sleep 2
    show_xray_status
    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

status() {
    show_status
    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

enable() {
    if [[ $release == "alpine" ]]; then
        rc-update add x-ui default
    else
        systemctl enable x-ui
    fi
    if [[ $? == 0 ]]; then
        LOGI "x-ui 已设为开机自启"
    else
        LOGE "x-ui 设置开机自启失败"
    fi

    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

disable() {
    if [[ $release == "alpine" ]]; then
        rc-update del x-ui
    else
        systemctl disable x-ui
    fi
    if [[ $? == 0 ]]; then
        LOGI "x-ui 已取消开机自启"
    else
        LOGE "x-ui 取消开机自启失败"
    fi

    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

show_log() {
    if [[ $release == "alpine" ]]; then
        echo -e "${green}\t1.${plain} 调试日志"
        echo -e "${green}\t0.${plain} 返回主菜单"
        read -rp "请选择: " choice

        case "$choice" in
        0)
            show_menu
            ;;
        1)
            grep -F 'x-ui[' /var/log/messages
            if [[ $# == 0 ]]; then
                before_show_menu
            fi
            ;;
        *)
            echo -e "${red}无效选项，请选择有效数字。${plain}\n"
            show_log
            ;;
        esac
    else
        echo -e "${green}\t1.${plain} 调试日志"
        echo -e "${green}\t2.${plain} 清除所有日志"
        echo -e "${green}\t0.${plain} 返回主菜单"
        read -rp "请选择: " choice

        case "$choice" in
        0)
            show_menu
            ;;
        1)
            journalctl -u x-ui -e --no-pager -f -p debug
            if [[ $# == 0 ]]; then
                before_show_menu
            fi
            ;;
        2)
            sudo journalctl --rotate
            sudo journalctl --vacuum-time=1s
            echo "所有日志已清空。"
            restart
            ;;
        *)
            echo -e "${red}无效选项，请选择有效数字。${plain}\n"
            show_log
            ;;
        esac
    fi
}

bbr_menu() {
    echo -e "${green}\t1.${plain} 开启 BBR"
    echo -e "${green}\t2.${plain} 关闭 BBR"
    echo -e "${green}\t0.${plain} 返回主菜单"
    read -rp "请选择: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        enable_bbr
        bbr_menu
        ;;
    2)
        disable_bbr
        bbr_menu
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        bbr_menu
        ;;
    esac
}

disable_bbr() {
    local conf="/etc/sysctl.d/99-xx-ui-tune.conf"
    local legacy="/etc/sysctl.d/99-bbr-x-ui.conf"

    if [[ $(sysctl -n net.ipv4.tcp_congestion_control) != "bbr" ]] && [[ ! -f "${conf}" ]] && [[ ! -f "${legacy}" ]]; then
        echo -e "${yellow}当前未启用 BBR。${plain}"
        before_show_menu
        return 0
    fi

    rm -f "${conf}" "${legacy}"

    if [ -f "/etc/sysctl.conf" ]; then
        sed -i 's/^net.core.default_qdisc/# &/'          /etc/sysctl.conf
        sed -i 's/^net.ipv4.tcp_congestion_control/# &/' /etc/sysctl.conf
    fi

    sysctl -w net.ipv4.tcp_congestion_control=cubic >/dev/null 2>&1 || true
    sysctl -w net.core.default_qdisc=fq_codel        >/dev/null 2>&1 || true
    sysctl --system >/dev/null 2>&1 || true

    if [[ $(sysctl -n net.ipv4.tcp_congestion_control) != "bbr" ]]; then
        echo -e "${green}已将 BBR 替换为 CUBIC，缓冲区与句柄调优一并撤销。${plain}"
    else
        echo -e "${red}替换 BBR 为 CUBIC 失败，请检查系统配置。${plain}"
    fi
}

enable_bbr() {
    modprobe tcp_bbr 2>/dev/null || true

    local avail cc qdisc
    avail=$(sysctl -n net.ipv4.tcp_available_congestion_control 2>/dev/null || echo "")
    cc="bbr"
    [[ "${avail}" == *bbr* ]] || cc="cubic"
    qdisc="fq"
    [[ "${cc}" == "cubic" ]] && qdisc="fq_codel"

    if [[ "${cc}" != "bbr" ]]; then
        echo -e "${yellow}当前内核不支持 BBR（需 4.9+ 且非 OpenVZ 旧内核），继续用 CUBIC。${plain}"
    fi

    # 缓冲区按内存分档，避免小内存机器被大窗口拖到 OOM
    local mem_mb max_buf
    mem_mb=$(awk '/^MemTotal:/{print int($2/1024)}' /proc/meminfo 2>/dev/null || echo 1024)
    [[ -z "${mem_mb}" || "${mem_mb}" -lt 128 ]] && mem_mb=512
    if   [[ ${mem_mb} -ge 4096 ]]; then max_buf=67108864
    elif [[ ${mem_mb} -ge 1024 ]]; then max_buf=33554432
    else                                max_buf=16777216
    fi

    local conf="/etc/sysctl.d/99-xx-ui-tune.conf"
    rm -f /etc/sysctl.d/99-bbr-x-ui.conf

    cat > "${conf}" <<EOF
# XX-UI 网络调优（${cc} + ${qdisc}）
# 还原：x-ui 菜单选「关闭 BBR」，或 rm -f ${conf} && sysctl --system
net.core.default_qdisc = ${qdisc}
net.ipv4.tcp_congestion_control = ${cc}
net.core.rmem_max = ${max_buf}
net.core.wmem_max = ${max_buf}
net.ipv4.tcp_rmem = 4096 87380 ${max_buf}
net.ipv4.tcp_wmem = 4096 65536 ${max_buf}
net.ipv4.tcp_fastopen = 3
net.ipv4.tcp_slow_start_after_idle = 0
net.ipv4.tcp_mtu_probing = 1
net.ipv4.tcp_notsent_lowat = 131072
net.core.somaxconn = 8192
net.ipv4.tcp_max_syn_backlog = 8192
fs.file-max = 1048576
EOF

    # 屏蔽 /etc/sysctl.conf 里的旧值，否则可能覆盖本文件
    if [ -f "/etc/sysctl.conf" ]; then
        sed -i 's/^net.core.default_qdisc/# &/'          /etc/sysctl.conf
        sed -i 's/^net.ipv4.tcp_congestion_control/# &/' /etc/sysctl.conf
    fi
    sysctl --system >/dev/null 2>&1 || true

    # 进程句柄数：高并发下默认 1024 会打满
    if [[ -f /etc/security/limits.conf ]] && ! grep -q '99-xx-ui-tune' /etc/security/limits.conf; then
        {
            echo "# 99-xx-ui-tune"
            echo "* soft nofile 1048576"
            echo "* hard nofile 1048576"
            echo "root soft nofile 1048576"
            echo "root hard nofile 1048576"
        } >> /etc/security/limits.conf
    fi

    if command -v systemctl >/dev/null 2>&1 && [[ -f /etc/systemd/system/x-ui.service ]]; then
        mkdir -p /etc/systemd/system/x-ui.service.d
        printf '[Service]\nLimitNOFILE=1048576\n' > /etc/systemd/system/x-ui.service.d/limits.conf
        systemctl daemon-reload >/dev/null 2>&1 || true
    fi

    if [[ $(sysctl -n net.ipv4.tcp_congestion_control) == "bbr" ]]; then
        echo -e "${green}BBR 启用成功，最大收发缓冲 $((max_buf / 1048576))MB，文件句柄 1048576。${plain}"
    elif [[ "${cc}" == "cubic" ]]; then
        echo -e "${green}当前内核无 BBR，已启用 CUBIC + 大缓冲调优。${plain}"
    else
        echo -e "${red}启用 BBR 失败，请检查系统配置。${plain}"
    fi
    echo -e "${yellow}※ 调优只在你的 VPS 带宽上限内提升吞吐，跨境外网加速不等于无限带宽。${plain}"
}

update_shell() {
    curl -fLRo /usr/bin/x-ui -z /usr/bin/x-ui https://github.com/xiasummer740/XX-UI/raw/main/x-ui.sh
    if [[ $? != 0 ]]; then
        echo ""
        LOGE "下载脚本失败，请检查本机能否访问 GitHub"
        before_show_menu
    else
        chmod +x /usr/bin/x-ui
        LOGI "脚本升级成功，请重新运行脚本"
        before_show_menu
    fi
}

# 0: running, 1: not running, 2: not installed
check_status() {
    if [[ $release == "alpine" ]]; then
        if [[ ! -f /etc/init.d/x-ui ]]; then
            return 2
        fi
        if [[ $(rc-service x-ui status | grep -F 'status: started' -c) == 1 ]]; then
            return 0
        else
            return 1
        fi
    else
        if [[ ! -f ${xui_service}/x-ui.service ]]; then
            return 2
        fi
        temp=$(systemctl status x-ui | grep Active | awk '{print $3}' | cut -d "(" -f2 | cut -d ")" -f1)
        if [[ "${temp}" == "running" ]]; then
            return 0
        else
            return 1
        fi
    fi
}

check_enabled() {
    if [[ $release == "alpine" ]]; then
        if [[ $(rc-update show | grep -F 'x-ui' | grep default -c) == 1 ]]; then
            return 0
        else
            return 1
        fi
    else
        temp=$(systemctl is-enabled x-ui)
        if [[ "${temp}" == "enabled" ]]; then
            return 0
        else
            return 1
        fi
    fi
}

check_uninstall() {
    check_status
    if [[ $? != 2 ]]; then
        echo ""
        LOGE "面板已安装，请勿重复安装"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

check_install() {
    check_status
    if [[ $? == 2 ]]; then
        echo ""
        LOGE "请先安装面板"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

show_status() {
    check_status
    case $? in
    0)
        echo -e "面板状态: ${green}运行中${plain}"
        show_enable_status
        ;;
    1)
        echo -e "面板状态: ${yellow}未运行${plain}"
        show_enable_status
        ;;
    2)
        echo -e "面板状态: ${red}未安装${plain}"
        ;;
    esac
    show_xray_status
}

show_enable_status() {
    check_enabled
    if [[ $? == 0 ]]; then
        echo -e "开机自启: ${green}已启用${plain}"
    else
        echo -e "开机自启: ${red}未启用${plain}"
    fi
}

check_xray_status() {
    count=$(ps -ef | grep "xray-linux" | grep -v "grep" | wc -l)
    if [[ count -ne 0 ]]; then
        return 0
    else
        return 1
    fi
}

show_xray_status() {
    check_xray_status
    if [[ $? == 0 ]]; then
        echo -e "xray 状态: ${green}运行中${plain}"
    else
        echo -e "xray 状态: ${red}未运行${plain}"
    fi
}

firewall_menu() {
    echo -e "${green}\t1.${plain} ${green}安装${plain} 防火墙"
    echo -e "${green}\t2.${plain} 端口列表（编号）"
    echo -e "${green}\t3.${plain} ${green}开放${plain} 端口"
    echo -e "${green}\t4.${plain} ${red}删除${plain} 端口"
    echo -e "${green}\t5.${plain} ${green}启用${plain} 防火墙"
    echo -e "${green}\t6.${plain} ${red}禁用${plain} 防火墙"
    echo -e "${green}\t7.${plain} 防火墙状态"
    echo -e "${green}\t0.${plain} 返回主菜单"
    read -rp "请选择: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        install_firewall
        firewall_menu
        ;;
    2)
        ufw status numbered
        firewall_menu
        ;;
    3)
        open_ports
        firewall_menu
        ;;
    4)
        delete_ports
        firewall_menu
        ;;
    5)
        ufw enable
        firewall_menu
        ;;
    6)
        ufw disable
        firewall_menu
        ;;
    7)
        ufw status verbose
        firewall_menu
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        firewall_menu
        ;;
    esac
}

install_firewall() {
    if ! command -v ufw &>/dev/null; then
        echo "未安装 ufw 防火墙，正在安装……"
        apt-get update
        apt-get install -y ufw
    else
        echo "ufw 防火墙已安装"
    fi

    # Check if the firewall is inactive
    if ufw status | grep -q "Status: active"; then
        echo "防火墙已启用"
    else
        echo "Activating firewall..."
        # Open the necessary ports
        ufw allow ssh
        ufw allow http
        ufw allow https
        ufw allow 2053/tcp #webPort
        ufw allow 2096/tcp #subport

        # Enable the firewall
        ufw --force enable
    fi
}

open_ports() {
    # Prompt the user to enter the ports they want to open
    read -rp "请输入要开放的端口（例如 80,443,2053 或范围 400-500）: " ports

    # Check if the input is valid
    if ! [[ $ports =~ ^([0-9]+|[0-9]+-[0-9]+)(,([0-9]+|[0-9]+-[0-9]+))*$ ]]; then
        echo "错误：输入无效。请输入逗号分隔的端口列表或端口范围（例如 80,443,2053 或 400-500）。" >&2
        exit 1
    fi

    # Open the specified ports using ufw
    IFS=',' read -ra PORT_LIST <<<"$ports"
    for port in "${PORT_LIST[@]}"; do
        if [[ $port == *-* ]]; then
            # Split the range into start and end ports
            start_port=$(echo $port | cut -d'-' -f1)
            end_port=$(echo $port | cut -d'-' -f2)
            # Open the port range
            ufw allow $start_port:$end_port/tcp
            ufw allow $start_port:$end_port/udp
        else
            # Open the single port
            ufw allow "$port"
        fi
    done

    # Confirm that the ports are opened
    echo "已放行指定端口："
    for port in "${PORT_LIST[@]}"; do
        if [[ $port == *-* ]]; then
            start_port=$(echo $port | cut -d'-' -f1)
            end_port=$(echo $port | cut -d'-' -f2)
            # Check if the port range has been successfully opened
            (ufw status | grep -q "$start_port:$end_port") && echo "$start_port-$end_port"
        else
            # Check if the individual port has been successfully opened
            (ufw status | grep -q "$port") && echo "$port"
        fi
    done
}

delete_ports() {
    # Display current rules with numbers
    echo "当前 ufw 规则："
    ufw status numbered

    # Ask the user how they want to delete rules
    echo "你想按哪种方式删除规则："
    echo "1) Rule numbers"
    echo "2) Ports"
    read -rp "请输入选择（1 或 2）: " choice

    if [[ $choice -eq 1 ]]; then
        # Deleting by rule numbers
        read -rp "请输入要删除的规则编号（如 1, 2）: " rule_numbers

        # Validate the input
        if ! [[ $rule_numbers =~ ^([0-9]+)(,[0-9]+)*$ ]]; then
            echo "错误：输入无效。请输入逗号分隔的规则编号。" >&2
            exit 1
        fi

        # Split numbers into an array
        IFS=',' read -ra RULE_NUMBERS <<<"$rule_numbers"
        for rule_number in "${RULE_NUMBERS[@]}"; do
            # Delete the rule by number
            ufw delete "$rule_number" || echo "删除规则编号 $rule_number 失败"
        done

        echo "选中的规则已删除。"

    elif [[ $choice -eq 2 ]]; then
        # Deleting by ports
        read -rp "请输入要删除的端口（例如 80,443,2053 或范围 400-500）: " ports

        # Validate the input
        if ! [[ $ports =~ ^([0-9]+|[0-9]+-[0-9]+)(,([0-9]+|[0-9]+-[0-9]+))*$ ]]; then
            echo "错误：输入无效。请输入逗号分隔的端口列表或端口范围（例如 80,443,2053 或 400-500）。" >&2
            exit 1
        fi

        # Split ports into an array
        IFS=',' read -ra PORT_LIST <<<"$ports"
        for port in "${PORT_LIST[@]}"; do
            if [[ $port == *-* ]]; then
                # Split the port range
                start_port=$(echo $port | cut -d'-' -f1)
                end_port=$(echo $port | cut -d'-' -f2)
                # Delete the port range
                ufw delete allow $start_port:$end_port/tcp
                ufw delete allow $start_port:$end_port/udp
            else
                # Delete a single port
                ufw delete allow "$port"
            fi
        done

        # Confirmation of deletion
        echo "已删除指定端口："
        for port in "${PORT_LIST[@]}"; do
            if [[ $port == *-* ]]; then
                start_port=$(echo $port | cut -d'-' -f1)
                end_port=$(echo $port | cut -d'-' -f2)
                # Check if the port range has been deleted
                (ufw status | grep -q "$start_port:$end_port") || echo "$start_port-$end_port"
            else
                # Check if the individual port has been deleted
                (ufw status | grep -q "$port") || echo "$port"
            fi
        done
    else
        echo "${red}Error:${plain} Invalid choice. Please enter 1 or 2." >&2
        exit 1
    fi
}

update_all_geofiles() {
    update_geofiles "main"
    update_geofiles "IR"
    update_geofiles "RU"
}

update_geofiles() {
    case "${1}" in
      "main") dat_files=(geoip geosite); dat_source="Loyalsoldier/v2ray-rules-dat";;
        "IR") dat_files=(geoip_IR geosite_IR); dat_source="chocolate4u/Iran-v2ray-rules" ;;
        "RU") dat_files=(geoip_RU geosite_RU); dat_source="runetfreedom/russia-v2ray-rules-dat";;
    esac
    for dat in "${dat_files[@]}"; do
        # Remove suffix for remote filename (e.g., geoip_IR -> geoip)
        remote_file="${dat%%_*}"
        curl -fLRo ${xui_folder}/bin/${dat}.dat -z ${xui_folder}/bin/${dat}.dat \
            https://github.com/${dat_source}/releases/latest/download/${remote_file}.dat
    done
}

update_geo() {
    echo -e "${green}\t1.${plain} Loyalsoldier（国内数据 geoip.dat, geosite.dat）"
    echo -e "${green}\t2.${plain} chocolate4u（伊朗数据 geoip_IR.dat, geosite_IR.dat）"
    echo -e "${green}\t3.${plain} runetfreedom（俄罗斯数据 geoip_RU.dat, geosite_RU.dat）"
    echo -e "${green}\t4.${plain} 全部更新"
    echo -e "${green}\t0.${plain} 返回主菜单"
    read -rp "请选择: " choice

    case "$choice" in
    0)
        show_menu
        ;;
    1)
        update_geofiles "main"
        echo -e "${green}Loyalsoldier 数据集更新成功！${plain}"
        restart
        ;;
    2)
        update_geofiles "IR"
        echo -e "${green}chocolate4u 数据集更新成功！${plain}"
        restart
        ;;
    3)
        update_geofiles "RU"
        echo -e "${green}runetfreedom 数据集更新成功！${plain}"
        restart
        ;;
    4)
        update_all_geofiles
        echo -e "${green}全部 GEO 文件更新成功！${plain}"
        restart
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        update_geo
        ;;
    esac

    before_show_menu
}

install_acme() {
    # Check if acme.sh is already installed
    if command -v ~/.acme.sh/acme.sh &>/dev/null; then
        LOGI "acme.sh is already installed."
        return 0
    fi

    LOGI "Installing acme.sh..."
    cd ~ || return 1 # Ensure you can change to the home directory

    curl -s https://get.acme.sh | sh
    if [ $? -ne 0 ]; then
        LOGE "acme.sh 安装失败。"
        return 1
    else
        LOGI "acme.sh 安装成功。"
    fi

    return 0
}

restore_service() {
    local svc="$1"
    if [[ -z "${svc}" ]]; then
        return 0
    fi
    if [[ "${svc}" == pid:* ]]; then
        local pid="${svc#pid:}"
        kill -CONT "${pid}" 2>/dev/null
        LOGI "Process ${pid} resumed."
        return 0
    fi
    if systemctl start "${svc}" 2>/dev/null; then
        LOGI "服务 ${svc} 已通过 systemctl 重启。"
        return 0
    fi
    if service "${svc}" start 2>/dev/null; then
        LOGI "服务 ${svc} 已通过 service 重启。"
        return 0
    fi
    if rc-service "${svc}" start 2>/dev/null; then
        LOGI "服务 ${svc} 已通过 rc-service 重启。"
        return 0
    fi
    LOGW "服务 ${svc} 重启失败，可能需要手动重启。"
}

ssl_cert_issue_main() {
    echo -e "${green}\t1.${plain} 获取 SSL 证书（域名）"
    echo -e "${green}\t2.${plain} 吊销证书"
    echo -e "${green}\t3.${plain} 强制续签"
    echo -e "${green}\t4.${plain} 查看现有域名"
    echo -e "${green}\t5.${plain} 设置面板证书路径"
    echo -e "${green}\t6.${plain} 获取 IP 地址 SSL 证书（6天有效期，自动续期）"
    echo -e "${green}\t0.${plain} 返回主菜单"

    read -rp "请选择: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        ssl_cert_issue
        ssl_cert_issue_main
        ;;
    2)
        local domains=$(find /root/cert/ -mindepth 1 -maxdepth 1 -type d -exec basename {} \;)
        if [ -z "$domains" ]; then
            echo "未找到可吊销的证书。"
        else
            echo "现有域名:"
            echo "$domains"
            read -rp "请输入要吊销证书的域名: " domain
            if echo "$domains" | grep -qw "$domain"; then
                ~/.acme.sh/acme.sh --revoke -d ${domain}
                LOGI "证书已吊销，域名: $domain"
            else
                echo "输入的域名无效。"
            fi
        fi
        ssl_cert_issue_main
        ;;
    3)
        local domains=$(find /root/cert/ -mindepth 1 -maxdepth 1 -type d -exec basename {} \;)
        if [ -z "$domains" ]; then
            echo "未找到可续签的证书。"
        else
            echo "现有域名:"
            echo "$domains"
            read -rp "请输入要续签证书的域名: " domain
            if echo "$domains" | grep -qw "$domain"; then
                ~/.acme.sh/acme.sh --renew -d ${domain} --force
                LOGI "已强制续签域名证书：$domain"
            else
                echo "输入的域名无效。"
            fi
        fi
        ssl_cert_issue_main
        ;;
    4)
        local domains=$(find /root/cert/ -mindepth 1 -maxdepth 1 -type d -exec basename {} \;)
        if [ -z "$domains" ]; then
            echo "未找到证书。"
        else
            echo "现有域名及路径:"
            for domain in $domains; do
                local cert_path="/root/cert/${domain}/fullchain.pem"
                local key_path="/root/cert/${domain}/privkey.pem"
                if [[ -f "${cert_path}" && -f "${key_path}" ]]; then
                    echo -e "Domain: ${domain}"
                    echo -e "\tCertificate Path: ${cert_path}"
                    echo -e "\t私钥路径：${key_path}"
                else
                    echo -e "域名：${domain} —— 证书或私钥缺失。"
                fi
            done
        fi
        ssl_cert_issue_main
        ;;
    5)
        local domains=$(find /root/cert/ -mindepth 1 -maxdepth 1 -type d -exec basename {} \;)
        if [ -z "$domains" ]; then
            echo "未找到证书。"
        else
            echo "可用域名:"
            echo "$domains"
            read -rp "请选择要设置面板路径的域名: " domain

            if echo "$domains" | grep -qw "$domain"; then
                local webCertFile="/root/cert/${domain}/fullchain.pem"
                local webKeyFile="/root/cert/${domain}/privkey.pem"

                if [[ -f "${webCertFile}" && -f "${webKeyFile}" ]]; then
                    ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
                    echo "面板证书路径已设置为域名: $domain"
                    echo "  - 证书文件: $webCertFile"
                    echo "  - 私钥文件: $webKeyFile"
                    restart
                else
                    echo "未找到域名对应的证书或私钥: $domain."
                fi
            else
                echo "输入的域名无效。"
            fi
        fi
        ssl_cert_issue_main
        ;;
    6)
        echo -e "${yellow}为 IP 地址申请 Let's Encrypt SSL 证书${plain}"
        echo -e "将用 shortlived 配置文件为你的服务器 IP 签发证书。"
        echo -e "${yellow}证书有效期约 6 天，由 acme.sh 定时任务自动续期。${plain}"
        echo -e "${yellow}80 端口必须对外开放且公网可达。${plain}"
        confirm "是否继续？" "y"
        if [[ $? == 0 ]]; then
            ssl_cert_issue_for_ip
        fi
        ssl_cert_issue_main
        ;;

    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        ssl_cert_issue_main
        ;;
    esac
}

ssl_cert_issue_for_ip() {
    LOGI "开始为服务器 IP 自动签发 SSL 证书……"
    LOGI "使用 Let's Encrypt shortlived 配置（约 6 天有效期，自动续期）"
    
    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')
    
    # Get server IP
    local server_ip=$(curl -s --max-time 3 https://api.ipify.org)
    if [ -z "$server_ip" ]; then
        server_ip=$(curl -s --max-time 3 https://4.ident.me)
    fi
    
    if [ -z "$server_ip" ]; then
        LOGE "获取服务器 IP 失败"
        return 1
    fi
    
    LOGI "检测到服务器 IP：${server_ip}"
    
    # Ask for optional IPv6
    local ipv6_addr=""
    read -rp "是否有 IPv6 地址需要包含？（留空跳过）: " ipv6_addr
    ipv6_addr="${ipv6_addr// /}"  # Trim whitespace
    
    # check for acme.sh first
    if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
        LOGI "acme.sh not found, installing..."
        install_acme
        if [ $? -ne 0 ]; then
            LOGE "安装 acme.sh 失败"
            return 1
        fi
    fi
    
    # install socat
    case "${release}" in
    ubuntu | debian | armbian)
        apt-get update >/dev/null 2>&1 && apt-get install socat -y >/dev/null 2>&1
        ;;
    fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol)
        dnf -y update >/dev/null 2>&1 && dnf -y install socat >/dev/null 2>&1
        ;;
    centos)
        if [[ "${VERSION_ID}" =~ ^7 ]]; then
            yum -y update >/dev/null 2>&1 && yum -y install socat >/dev/null 2>&1
        else
            dnf -y update >/dev/null 2>&1 && dnf -y install socat >/dev/null 2>&1
        fi
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm socat >/dev/null 2>&1
        ;;
    opensuse-tumbleweed | opensuse-leap)
        zypper refresh >/dev/null 2>&1 && zypper -q install -y socat >/dev/null 2>&1
        ;;
    alpine)
        apk add socat curl openssl >/dev/null 2>&1
        ;;
    *)
        LOGW "当前系统不支持自动安装 socat"
        ;;
    esac
    
    # Create certificate directory
    certPath="/root/cert/ip"
    mkdir -p "$certPath"
    
    # Build domain arguments
    local domain_args="-d ${server_ip}"
    if [[ -n "$ipv6_addr" ]] && is_ipv6 "$ipv6_addr"; then
        domain_args="${domain_args} -d ${ipv6_addr}"
        LOGI "Including IPv6 address: ${ipv6_addr}"
    fi
    
    # Choose port for HTTP-01 listener (default 80, allow override)
    local WebPort=""
    read -rp "ACME HTTP-01 验证端口（默认 80）: " WebPort
    WebPort="${WebPort:-80}"
    if ! [[ "${WebPort}" =~ ^[0-9]+$ ]] || ((WebPort < 1 || WebPort > 65535)); then
        LOGE "端口无效，回退到 80。"
        WebPort=80
    fi
    LOGI "使用端口 ${WebPort} 为 IP 签发证书：${server_ip}"
    if [[ "${WebPort}" -ne 80 ]]; then
        LOGI "提醒：Let's Encrypt 仍然访问 80 端口，请把外部 80 转发到 ${WebPort} 完成验证。"
    fi

    while true; do
        if is_port_in_use "${WebPort}"; then
            LOGI "端口 ${WebPort} 已被占用。"

            local alt_port=""
            read -rp "输入其他端口（留空放弃）: " alt_port
            alt_port="${alt_port// /}"
            if [[ -z "${alt_port}" ]]; then
                LOGE "端口 ${WebPort} 被占用，无法继续签发。"
                return 1
            fi
            if ! [[ "${alt_port}" =~ ^[0-9]+$ ]] || ((alt_port < 1 || alt_port > 65535)); then
                LOGE "端口无效。"
                return 1
            fi
            WebPort="${alt_port}"
            continue
        else
            LOGI "端口 ${WebPort} 空闲，可用于独立验证。"
            break
        fi
    done
    
    # Reload command - restarts panel after renewal
    local reloadCmd="systemctl restart x-ui 2>/dev/null || rc-service x-ui restart 2>/dev/null"
    
    # issue the certificate for IP with shortlived profile
    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force
    ~/.acme.sh/acme.sh --issue \
        ${domain_args} \
        --standalone \
        --server letsencrypt \
        --certificate-profile shortlived \
        --days 6 \
        --httpport ${WebPort} \
        --force
    
    if [ $? -ne 0 ]; then
        LOGE "为 IP 签发证书失败：${server_ip}"
        LOGE "请确认端口 ${WebPort} 已开放且服务器公网可达"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/${server_ip} 2>/dev/null
        [[ -n "$ipv6_addr" ]] && rm -rf ~/.acme.sh/${ipv6_addr} 2>/dev/null
        rm -rf ${certPath} 2>/dev/null
        return 1
    else
        LOGI "已成功为 IP 签发证书：${server_ip}"
    fi
    
    # Install the certificate
    # Note: acme.sh may report "Reload error" and exit non-zero if reloadcmd fails,
    # but the cert files are still installed. We check for files instead of exit code.
    ~/.acme.sh/acme.sh --installcert -d ${server_ip} \
        --key-file "${certPath}/privkey.pem" \
        --fullchain-file "${certPath}/fullchain.pem" \
        --reloadcmd "${reloadCmd}" 2>&1 || true
    
    # Verify certificate files exist (don't rely on exit code - reloadcmd failure causes non-zero)
    if [[ ! -f "${certPath}/fullchain.pem" || ! -f "${certPath}/privkey.pem" ]]; then
        LOGE "安装后未找到证书文件"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/${server_ip} 2>/dev/null
        [[ -n "$ipv6_addr" ]] && rm -rf ~/.acme.sh/${ipv6_addr} 2>/dev/null
        rm -rf ${certPath} 2>/dev/null
        return 1
    fi
    
    LOGI "证书文件安装成功"
    
    # enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade >/dev/null 2>&1
    chmod 600 $certPath/privkey.pem 2>/dev/null
    chmod 644 $certPath/fullchain.pem 2>/dev/null
    
    # Set certificate paths for the panel
    local webCertFile="${certPath}/fullchain.pem"
    local webKeyFile="${certPath}/privkey.pem"
    
    if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
        ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
        LOGI "证书已配置到面板"
        LOGI "  - 证书文件: $webCertFile"
        LOGI "  - 私钥文件: $webKeyFile"
        LOGI "  - 有效期：约 6 天（由 acme.sh 定时任务自动续期）"
        echo -e "${green}访问地址: https://${server_ip}:${existing_port}${existing_webBasePath}${plain}"
        LOGI "即将重启面板以应用 SSL 证书……"
        restart
        return 0
    else
        LOGE "安装后未找到证书文件"
        return 1
    fi
}

ssl_cert_issue() {
    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')
    # check for acme.sh first
    if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
        echo "未找到 acme.sh，将开始安装"
        install_acme
        if [ $? -ne 0 ]; then
            LOGE "安装 acme 失败，请查看日志"
            exit 1
        fi
    fi

    # install socat
    case "${release}" in
    ubuntu | debian | armbian)
        apt-get update >/dev/null 2>&1 && apt-get install socat -y >/dev/null 2>&1
        ;;
    fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol)
        dnf -y update >/dev/null 2>&1 && dnf -y install socat >/dev/null 2>&1
        ;;
    centos)
        if [[ "${VERSION_ID}" =~ ^7 ]]; then
            yum -y update >/dev/null 2>&1 && yum -y install socat >/dev/null 2>&1
        else
            dnf -y update >/dev/null 2>&1 && dnf -y install socat >/dev/null 2>&1
        fi
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm socat >/dev/null 2>&1
        ;;
    opensuse-tumbleweed | opensuse-leap)
        zypper refresh >/dev/null 2>&1 && zypper -q install -y socat >/dev/null 2>&1
        ;;
    alpine)
        apk add socat curl openssl >/dev/null 2>&1
        ;;
    *)
        LOGW "当前系统不支持自动安装 socat"
        ;;
    esac
    if [ $? -ne 0 ]; then
        LOGE "安装 socat 失败，请查看日志"
        exit 1
    else
        LOGI "socat 安装成功……"
    fi

    # get the domain here, and we need to verify it
    local domain=""
    while true; do
        read -rp "请输入您的域名: " domain
        domain="${domain// /}"  # Trim whitespace
        
        if [[ -z "$domain" ]]; then
            LOGE "域名不能为空，请重试。"
            continue
        fi
        
        if ! is_domain "$domain"; then
            LOGE "域名格式无效：${domain}，请输入正确的域名。"
            continue
        fi
        
        break
    done
    LOGD "你的域名是：${domain}，正在检查……"
    SSL_ISSUED_DOMAIN="${domain}"

    # detect existing certificate and reuse it if present
    # Also verify the actual key file exists — acme.sh may have a stale entry
    # from a previous failed attempt where the .key file was never created.
    local cert_exists=0
    local acme_ecc_dir="${HOME}/.acme.sh/${domain}_ecc"
    local acme_rsa_dir="${HOME}/.acme.sh/${domain}"
    if ~/.acme.sh/acme.sh --list 2>/dev/null | awk '{print $1}' | grep -Fxq "${domain}"; then
        if [[ -f "${acme_ecc_dir}/${domain}.key" ]] || [[ -f "${acme_rsa_dir}/${domain}.key" ]]; then
            cert_exists=1
            local certInfo=$(~/.acme.sh/acme.sh --list 2>/dev/null | grep -F "${domain}")
            LOGI "已存在 ${domain} 的证书，将直接复用。"
            [[ -n "${certInfo}" ]] && LOGI "${certInfo}"
        else
            LOGW "检测到 ${domain} 的 acme.sh 残留记录（私钥文件缺失），将重新签发。"
            rm -rf "${acme_ecc_dir}" 2>/dev/null
            rm -rf "${acme_rsa_dir}" 2>/dev/null
        fi
    else
        LOGI "你的域名已可签发证书……"
    fi

    # create a directory for the certificate
    certPath="/root/cert/${domain}"
    if [ ! -d "$certPath" ]; then
        mkdir -p "$certPath"
    else
        rm -rf "$certPath"
        mkdir -p "$certPath"
    fi

    # get the port number for the standalone server
    local WebPort=80
    local use_webroot=0
    local webroot_path=""
    local stopped_service=""

    read -rp "请选择使用的端口（默认为 80）: " WebPort
    if [[ ${WebPort} -gt 65535 || ${WebPort} -lt 1 ]]; then
        LOGE "输入的 ${WebPort} 无效，将使用默认端口 80。"
        WebPort=80
    fi
    LOGI "将使用端口 ${WebPort} 签发证书。"

    # ——— Port conflict detection & resolution ———
    if is_port_in_use "${WebPort}"; then
        echo ""
        LOGW "端口 ${WebPort} 已被其它进程占用。"

        # Detect which web server (if any) is running
        local web_server_svc=""
        local detected_webroot=""
        if command -v nginx &>/dev/null; then
            web_server_svc="nginx"
            detected_webroot=$(grep -rh "root " /etc/nginx/conf.d/ /etc/nginx/sites-enabled/ /etc/nginx/sites-available/ 2>/dev/null | grep -v "#" | head -1 | awk '{print $2}' | tr -d ';')
            [[ -z "${detected_webroot}" ]] && detected_webroot=$(grep -rh "root " /etc/nginx/nginx.conf 2>/dev/null | grep -v "#" | head -1 | awk '{print $2}' | tr -d ';')
            [[ -z "${detected_webroot}" ]] && detected_webroot="/usr/share/nginx/html"
        elif command -v apache2 &>/dev/null; then
            web_server_svc="apache2"
            detected_webroot=$(grep -rh "DocumentRoot " /etc/apache2/sites-enabled/ /etc/apache2/sites-available/ 2>/dev/null | grep -v "#" | head -1 | awk '{print $2}')
            [[ -z "${detected_webroot}" ]] && detected_webroot="/var/www/html"
        elif command -v httpd &>/dev/null; then
            web_server_svc="httpd"
            detected_webroot=$(grep -rh "DocumentRoot " /etc/httpd/conf.d/ /etc/httpd/conf/ 2>/dev/null | grep -v "#" | head -1 | awk '{print $2}')
            [[ -z "${detected_webroot}" ]] && detected_webroot="/var/www/html"
        elif command -v caddy &>/dev/null; then
            web_server_svc="caddy"
            detected_webroot="/var/www/html"
        fi

        echo -e "${yellow}端口 ${WebPort} 已被占用，请选择解决方案：${plain}"
        echo -e "${green}  1.${plain} Webroot 模式 — 通过现有 Web 服务器验证（${green}推荐，不占用端口${plain}）"
        if [[ -n "${web_server_svc}" ]]; then
            echo -e "     → 检测到 ${web_server_svc}，自动 webroot: ${detected_webroot}"
        fi
        echo -e "${green}  2.${plain} 临时停服模式 — 停止占用端口的服务 → 签发证书 → 自动恢复"
        echo -e "${green}  3.${plain} 更换端口 — 使用其他端口（需外部端口转发 80→新端口）"
        echo -e "${green}  0.${plain} 放弃"
        read -rp "请选择 [1]: " port_choice
        port_choice="${port_choice:-1}"

        case "${port_choice}" in
        1)
            use_webroot=1
            if [[ -n "${web_server_svc}" && -d "${detected_webroot}" ]]; then
                webroot_path="${detected_webroot}"
                LOGI "使用 webroot 模式，自动识别的路径：${webroot_path}（${web_server_svc}）"
            else
                read -rp "请输入 Web 服务器的根目录路径: " webroot_path
                webroot_path="${webroot_path// /}"
                if [[ ! -d "${webroot_path}" ]]; then
                    LOGE "路径 ${webroot_path} 不存在，尝试创建..."
                    mkdir -p "${webroot_path}" 2>/dev/null || {
                        LOGE "无法创建目录，放弃。"
                        exit 1
                    }
                fi
            fi
            mkdir -p "${webroot_path}/.well-known/acme-challenge"
            LOGI "ACME webroot 验证目录已准备：${webroot_path}/.well-known/acme-challenge"
            ;;
        2)
            if [[ -n "${web_server_svc}" ]]; then
                stopped_service="${web_server_svc}"
                LOGI "Temporarily stopping ${stopped_service}..."
                if systemctl stop "${stopped_service}" 2>/dev/null; then
                    LOGI "${stopped_service} 已通过 systemctl 停止。"
                elif service "${stopped_service}" stop 2>/dev/null; then
                    LOGI "${stopped_service} 已通过 service 停止。"
                elif rc-service "${stopped_service}" stop 2>/dev/null; then
                    LOGI "${stopped_service} 已通过 rc-service 停止。"
                else
                    LOGE "停止 ${stopped_service} 失败，请手动停止后重试。"
                    exit 1
                fi
                sleep 1
            else
                # Try to kill the process holding the port
                local pid_holder=""
                if command -v ss &>/dev/null; then
                    pid_holder=$(ss -tlnp 2>/dev/null | grep ":${WebPort} " | grep -oP 'pid=\K[0-9]+' | head -1)
                fi
                if [[ -n "${pid_holder}" ]]; then
                    stopped_service="pid:${pid_holder}"
                    kill -STOP "${pid_holder}" 2>/dev/null
                    LOGI "进程 ${pid_holder} 已挂起（证书安装完成后会自动恢复）。"
                else
                    LOGE "无法确定哪个进程占用端口 ${WebPort}，已中止。"
                    exit 1
                fi
            fi
            ;;
        3)
            read -rp "请输入替代端口: " WebPort
            if ! [[ "${WebPort}" =~ ^[0-9]+$ ]] || ((WebPort < 1 || WebPort > 65535)); then
                LOGE "无效端口，放弃。"
                exit 1
            fi
            LOGI "将使用端口 ${WebPort}。"
            echo -e "${yellow}注意：Let's Encrypt 始终从外部访问 80 端口！${plain}"
            echo -e "${yellow}请确保已将外部 80 端口转发到本机 ${WebPort} 端口。${plain}"
            read -rp "确认继续？ [y/N]: " confirm_forward
            if [[ "${confirm_forward}" != "y" && "${confirm_forward}" != "Y" ]]; then
                LOGE "User cancelled."
                exit 1
            fi
            ;;
        *)
            LOGE "User cancelled."
            exit 1
            ;;
        esac
        echo ""
    fi
    # ——— End port conflict resolution ———

    if [[ ${cert_exists} -eq 0 ]]; then
        # issue the certificate
        ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force
        local issue_rc=0
        if [[ ${use_webroot} -eq 1 ]]; then
            ~/.acme.sh/acme.sh --issue -d ${domain} --webroot "${webroot_path}" --force
            issue_rc=$?
        else
            ~/.acme.sh/acme.sh --issue -d ${domain} --listen-v6 --standalone --httpport ${WebPort} --force
            issue_rc=$?
        fi
        if [[ ${issue_rc} -ne 0 ]]; then
            LOGE "签发证书失败，请查看日志。"
            rm -rf ~/.acme.sh/${domain}
            rm -rf "${acme_ecc_dir}" 2>/dev/null
            [[ -n "${stopped_service}" ]] && restore_service "${stopped_service}"
            exit 1
        else
            LOGI "证书签发成功，正在安装证书……"
        fi
    else
        LOGI "使用已有证书，正在安装……"
    fi

    reloadCmd="x-ui restart"

    LOGI "ACME 默认 --reloadcmd 为：${yellow}x-ui restart"
    LOGI "该命令会在每次签发和续期时执行。"
    read -rp "是否修改 ACME 的 --reloadcmd？(y/n): " setReloadcmd
    if [[ "$setReloadcmd" == "y" || "$setReloadcmd" == "Y" ]]; then
        echo -e "\n${green}\t1.${plain} 预设: systemctl reload nginx ; x-ui restart"
        echo -e "${green}\t2.${plain} 输入自定义命令"
        echo -e "${green}\t0.${plain} 保持默认"
        read -rp "请选择: " choice
        case "$choice" in
        1)
            LOGI "reloadcmd 为：systemctl reload nginx ; x-ui restart"
            reloadCmd="systemctl reload nginx ; x-ui restart"
            ;;
        2)  
            LOGD "建议把 x-ui restart 放在最后，这样其它服务失败时不会报错"
            read -rp "请输入你的 reloadcmd（例如：systemctl reload nginx ; x-ui restart）：" reloadCmd
            LOGI "你的 reloadcmd 是：${reloadCmd}"
            ;;
        *)
            LOGI "保持默认 reloadcmd"
            ;;
        esac
    fi

    # install the certificate
    local installOutput=""
    installOutput=$(~/.acme.sh/acme.sh --installcert -d ${domain} \
        --key-file /root/cert/${domain}/privkey.pem \
        --fullchain-file /root/cert/${domain}/fullchain.pem --reloadcmd "${reloadCmd}" 2>&1)
    local installRc=$?
    echo "${installOutput}"

    local installWroteFiles=0
    if echo "${installOutput}" | grep -q "Installing key to:" && echo "${installOutput}" | grep -q "Installing full chain to:"; then
        installWroteFiles=1
    fi

    if [[ -f "/root/cert/${domain}/privkey.pem" && -f "/root/cert/${domain}/fullchain.pem" && ( ${installRc} -eq 0 || ${installWroteFiles} -eq 1 ) ]]; then
        LOGI "证书安装成功，正在开启自动续期……"
    else
        LOGE "证书安装失败，已退出。"
        if [[ ${cert_exists} -eq 0 ]]; then
            rm -rf ~/.acme.sh/${domain}
        fi
        [[ -n "${stopped_service}" ]] && restore_service "${stopped_service}"
        exit 1
    fi

    # Restore any service we temporarily stopped — cert is installed now
    [[ -n "${stopped_service}" ]] && restore_service "${stopped_service}"

    # enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade
    if [ $? -ne 0 ]; then
        LOGE "自动续期失败，证书详情："
        ls -lah cert/*
        chmod 600 $certPath/privkey.pem
        chmod 644 $certPath/fullchain.pem
        exit 1
    else
        LOGI "自动续期成功，证书详情："
        ls -lah cert/*
        chmod 600 $certPath/privkey.pem
        chmod 644 $certPath/fullchain.pem
    fi

    # Prompt user to set panel paths after successful certificate installation
    read -rp "是否为此面板设置此证书？ (y/n): " setPanel
    if [[ "$setPanel" == "y" || "$setPanel" == "Y" ]]; then
        local webCertFile="/root/cert/${domain}/fullchain.pem"
        local webKeyFile="/root/cert/${domain}/privkey.pem"

        if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
            ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
            LOGI "面板证书路径已设置为域名: $domain"
            LOGI "  - 证书文件: $webCertFile"
            LOGI "  - 私钥文件: $webKeyFile"
            echo -e "${green}访问地址: https://${domain}:${existing_port}${existing_webBasePath}${plain}"
            restart
        else
            LOGE "错误：域名 $domain 的证书或私钥文件不存在。"
        fi
    else
        LOGI "跳过面板路径设置。"
    fi
}

ssl_cert_issue_CF() {
    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')
    LOGI "****** 使用说明 ******"
    LOGI "请按以下步骤完成操作："
    LOGI "1. Cloudflare Registered E-mail."
    LOGI "2. Cloudflare 全局 API Key。"
    LOGI "3. 域名。"
    LOGI "4. 证书签发后会询问是否把该证书设置给面板（可选）。"
    LOGI "5. 脚本还支持安装后自动续期 SSL 证书。"

    confirm "确认信息并继续？ [y/n]" "y"

    if [ $? -eq 0 ]; then
        # Check for acme.sh first
        if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
            echo "未找到 acme.sh，将开始安装。"
            install_acme
            if [ $? -ne 0 ]; then
                LOGE "安装 acme 失败，请查看日志。"
                exit 1
            fi
        fi

        CF_Domain=""

        LOGD "Please set a domain name:"
        read -rp "请输入你的域名：" CF_Domain
        LOGD "你的域名已设为：${CF_Domain}"

        # Set up Cloudflare API details
        CF_GlobalKey=""
        CF_AccountEmail=""
        LOGD "请设置 API Key："
        read -rp "请输入你的 Key：" CF_GlobalKey
        LOGD "你的 API Key 是：${CF_GlobalKey}"

        LOGD "请设置注册邮箱："
        read -rp "请输入你的邮箱：" CF_AccountEmail
        LOGD "你的注册邮箱是：${CF_AccountEmail}"

        # Set the default CA to Let's Encrypt
        ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force
        if [ $? -ne 0 ]; then
            LOGE "Default CA, Let'sEncrypt fail, script exiting..."
            exit 1
        fi

        export CF_Key="${CF_GlobalKey}"
        export CF_Email="${CF_AccountEmail}"

        # Issue the certificate using Cloudflare DNS
        ~/.acme.sh/acme.sh --issue --dns dns_cf -d ${CF_Domain} -d *.${CF_Domain} --log --force
        if [ $? -ne 0 ]; then
            LOGE "证书签发失败，脚本退出……"
            exit 1
        else
            LOGI "证书签发成功，正在安装……"
        fi

         # Install the certificate
        certPath="/root/cert/${CF_Domain}"
        if [ -d "$certPath" ]; then
            rm -rf ${certPath}
        fi

        mkdir -p ${certPath}
        if [ $? -ne 0 ]; then
            LOGE "创建目录失败：${certPath}"
            exit 1
        fi

        reloadCmd="x-ui restart"

        LOGI "ACME 默认 --reloadcmd 为：${yellow}x-ui restart"
        LOGI "该命令会在每次签发和续期时执行。"
        read -rp "是否修改 ACME 的 --reloadcmd？(y/n): " setReloadcmd
        if [[ "$setReloadcmd" == "y" || "$setReloadcmd" == "Y" ]]; then
            echo -e "\n${green}\t1.${plain} 预设: systemctl reload nginx ; x-ui restart"
            echo -e "${green}\t2.${plain} 输入自定义命令"
            echo -e "${green}\t0.${plain} 保持默认"
            read -rp "请选择: " choice
            case "$choice" in
            1)
                LOGI "reloadcmd 为：systemctl reload nginx ; x-ui restart"
                reloadCmd="systemctl reload nginx ; x-ui restart"
                ;;
            2)  
                LOGD "建议把 x-ui restart 放在最后，这样其它服务失败时不会报错"
                read -rp "请输入你的 reloadcmd（例如：systemctl reload nginx ; x-ui restart）：" reloadCmd
                LOGI "你的 reloadcmd 是：${reloadCmd}"
                ;;
            *)
                LOGI "保持默认 reloadcmd"
                ;;
            esac
        fi
        ~/.acme.sh/acme.sh --installcert -d ${CF_Domain} -d *.${CF_Domain} \
            --key-file ${certPath}/privkey.pem \
            --fullchain-file ${certPath}/fullchain.pem --reloadcmd "${reloadCmd}"
        
        if [ $? -ne 0 ]; then
            LOGE "证书安装失败，脚本退出……"
            exit 1
        else
            LOGI "证书安装成功，正在开启自动更新……"
        fi

        # Enable auto-update
        ~/.acme.sh/acme.sh --upgrade --auto-upgrade
        if [ $? -ne 0 ]; then
            LOGE "自动更新设置失败，脚本退出……"
            exit 1
        else
            LOGI "证书已安装并开启自动续期，具体信息如下："
            ls -lah ${certPath}/*
            chmod 600 ${certPath}/privkey.pem
            chmod 644 ${certPath}/fullchain.pem
        fi

        # Prompt user to set panel paths after successful certificate installation
        read -rp "是否为此面板设置此证书？ (y/n): " setPanel
        if [[ "$setPanel" == "y" || "$setPanel" == "Y" ]]; then
            local webCertFile="${certPath}/fullchain.pem"
            local webKeyFile="${certPath}/privkey.pem"

            if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
                ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
                LOGI "面板证书路径已设置为域名: $CF_Domain"
                LOGI "  - 证书文件: $webCertFile"
                LOGI "  - 私钥文件: $webKeyFile"
                echo -e "${green}访问地址: https://${CF_Domain}:${existing_port}${existing_webBasePath}${plain}"
                restart
            else
                LOGE "错误：域名 $CF_Domain 的证书或私钥文件不存在。"
            fi
        else
            LOGI "跳过面板路径设置。"
        fi
    else
        show_menu
    fi
}

run_speedtest() {
    # Check if Speedtest is already installed
    if ! command -v speedtest &>/dev/null; then
        # If not installed, determine installation method
        if command -v snap &>/dev/null; then
            # Use snap to install Speedtest
            echo "正在用 snap 安装 Speedtest……"
            snap install speedtest
        else
            # Fallback to using package managers
            local pkg_manager=""
            local speedtest_install_script=""

            if command -v dnf &>/dev/null; then
                pkg_manager="dnf"
                speedtest_install_script="https://packagecloud.io/install/repositories/ookla/speedtest-cli/script.rpm.sh"
            elif command -v yum &>/dev/null; then
                pkg_manager="yum"
                speedtest_install_script="https://packagecloud.io/install/repositories/ookla/speedtest-cli/script.rpm.sh"
            elif command -v apt-get &>/dev/null; then
                pkg_manager="apt-get"
                speedtest_install_script="https://packagecloud.io/install/repositories/ookla/speedtest-cli/script.deb.sh"
            elif command -v apt &>/dev/null; then
                pkg_manager="apt"
                speedtest_install_script="https://packagecloud.io/install/repositories/ookla/speedtest-cli/script.deb.sh"
            fi

            if [[ -z $pkg_manager ]]; then
                echo "错误：未找到包管理器，你可能需要手动安装 Speedtest。"
                return 1
            else
                echo "正在用 $pkg_manager 安装 Speedtest……"
                curl -s $speedtest_install_script | bash
                $pkg_manager install -y speedtest
            fi
        fi
    fi

    speedtest
}



ip_validation() {
    ipv6_regex="^(([0-9a-fA-F]{1,4}:){7,7}[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,7}:|([0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}|([0-9a-fA-F]{1,4}:){1,5}(:[0-9a-fA-F]{1,4}){1,2}|([0-9a-fA-F]{1,4}:){1,4}(:[0-9a-fA-F]{1,4}){1,3}|([0-9a-fA-F]{1,4}:){1,3}(:[0-9a-fA-F]{1,4}){1,4}|([0-9a-fA-F]{1,4}:){1,2}(:[0-9a-fA-F]{1,4}){1,5}|[0-9a-fA-F]{1,4}:((:[0-9a-fA-F]{1,4}){1,6})|:((:[0-9a-fA-F]{1,4}){1,7}|:)|fe80:(:[0-9a-fA-F]{0,4}){0,4}%[0-9a-zA-Z]{1,}|::(ffff(:0{1,4}){0,1}:){0,1}((25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])|([0-9a-fA-F]{1,4}:){1,4}:((25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9])\.){3,3}(25[0-5]|(2[0-4]|1{0,1}[0-9]){0,1}[0-9]))$"
    ipv4_regex="^((25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9][0-9]?|0)\.){3}(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9][0-9]?|0)$"
}

iplimit_main() {
    echo -e "\n${green}\t1.${plain} 安装 Fail2ban 并配置 IP 限制"
    echo -e "${green}\t2.${plain} 修改封禁时长"
    echo -e "${green}\t3.${plain} 解封所有 IP"
    echo -e "${green}\t4.${plain} 封禁日志"
    echo -e "${green}\t5.${plain} 封禁 IP 地址"
    echo -e "${green}\t6.${plain} 解封 IP 地址"
    echo -e "${green}\t7.${plain} 实时日志"
    echo -e "${green}\t8.${plain} 服务状态"
    echo -e "${green}\t9.${plain} 重启服务"
    echo -e "${green}\t10.${plain} 卸载 Fail2ban 和 IP 限制"
    echo -e "${green}\t0.${plain} 返回主菜单"
    read -rp "请选择: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        confirm "是否继续安装 Fail2ban 和 IP 限制？" "y"
        if [[ $? == 0 ]]; then
            install_iplimit
        else
            iplimit_main
        fi
        ;;
    2)
        read -rp "请输入新的封禁时长（分钟）[默认 30]：" NUM
        if [[ $NUM =~ ^[0-9]+$ ]]; then
            create_iplimit_jails ${NUM}
            if [[ $release == "alpine" ]]; then
                rc-service fail2ban restart
            else
                systemctl restart fail2ban
            fi
        else
            echo -e "${red}${NUM} is not a number! Please, try again.${plain}"
        fi
        iplimit_main
        ;;
    3)
        confirm "是否解封 IP 限制中的所有 IP？" "y"
        if [[ $? == 0 ]]; then
            fail2ban-client reload --restart --unban 3x-ipl
            truncate -s 0 "${iplimit_banned_log_path}"
            echo -e "${green}已成功解封全部用户。${plain}"
            iplimit_main
        else
            echo -e "${yellow}Cancelled.${plain}"
        fi
        iplimit_main
        ;;
    4)
        show_banlog
        iplimit_main
        ;;
    5)
        read -rp "请输入要封禁的 IP 地址：" ban_ip
        ip_validation
        if [[ $ban_ip =~ $ipv4_regex || $ban_ip =~ $ipv6_regex ]]; then
            fail2ban-client set 3x-ipl banip "$ban_ip"
            echo -e "${green}IP ${ban_ip} 已被成功封禁。${plain}"
        else
            echo -e "${red}IP 地址格式无效，请重试。${plain}"
        fi
        iplimit_main
        ;;
    6)
        read -rp "请输入要解封的 IP 地址：" unban_ip
        ip_validation
        if [[ $unban_ip =~ $ipv4_regex || $unban_ip =~ $ipv6_regex ]]; then
            fail2ban-client set 3x-ipl unbanip "$unban_ip"
            echo -e "${green}IP ${unban_ip} 已成功解封。${plain}"
        else
            echo -e "${red}IP 地址格式无效，请重试。${plain}"
        fi
        iplimit_main
        ;;
    7)
        tail -f /var/log/fail2ban.log
        iplimit_main
        ;;
    8)
        service fail2ban status
        iplimit_main
        ;;
    9)
        if [[ $release == "alpine" ]]; then
            rc-service fail2ban restart
        else
            systemctl restart fail2ban
        fi
        iplimit_main
        ;;
    10)
        remove_iplimit
        iplimit_main
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        iplimit_main
        ;;
    esac
}

install_iplimit() {
    if ! command -v fail2ban-client &>/dev/null; then
        echo -e "${green}未安装 fail2ban，正在安装……${plain}\n"

        # Install fail2ban together with nftables. Recent fail2ban packages
        # default to `banaction = nftables-multiport` in /etc/fail2ban/jail.conf,
        # but the `nftables` package isn't pulled in as a dependency on most
        # minimal server images (Debian 12+, Ubuntu 24+, fresh RHEL-family).
        # Without `nft` in PATH the default sshd jail fails to ban with
        #   stderr: '/bin/sh: 1: nft: not found'
        # even though our own 3x-ipl jail uses iptables. Bundling the binary
        # at install time prevents that confusing log spam for new installs.
        case "${release}" in
        ubuntu)
            apt-get update
            if [[ "${os_version}" -ge 24 ]]; then
                apt-get install python3-pip -y
                python3 -m pip install pyasynchat --break-system-packages
            fi
            apt-get install fail2ban nftables -y
            ;;
        debian)
            apt-get update
            if [ "$os_version" -ge 12 ]; then
                apt-get install -y python3-systemd
            fi
            apt-get install -y fail2ban nftables
            ;;
        armbian)
            apt-get update && apt-get install fail2ban nftables -y
            ;;
        fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol)
            dnf -y update && dnf -y install fail2ban nftables
            ;;
        centos)
            if [[ "${VERSION_ID}" =~ ^7 ]]; then
                yum update -y && yum install epel-release -y
                yum -y install fail2ban nftables
            else
                dnf -y update && dnf -y install fail2ban nftables
            fi
            ;;
        arch | manjaro | parch)
            pacman -Syu --noconfirm fail2ban nftables
            ;;
        alpine)
            apk add fail2ban nftables
            ;;
        *)
            echo -e "${red}不支持当前操作系统，请检查脚本并手动安装所需软件包。${plain}\n"
            exit 1
            ;;
        esac

        if ! command -v fail2ban-client &>/dev/null; then
            echo -e "${red}fail2ban 安装失败。${plain}\n"
            exit 1
        fi

        echo -e "${green}fail2ban 安装成功！${plain}\n"
    else
        echo -e "${yellow}fail2ban 已安装。${plain}\n"
    fi

    echo -e "${green}正在配置 IP 限制……${plain}\n"

    # make sure there's no conflict for jail files
    iplimit_remove_conflicts

    # Check if log file exists
    if ! test -f "${iplimit_banned_log_path}"; then
        touch ${iplimit_banned_log_path}
    fi

    # Check if service log file exists so fail2ban won't return error
    if ! test -f "${iplimit_log_path}"; then
        touch ${iplimit_log_path}
    fi

    # Create the iplimit jail files
    # we didn't pass the bantime here to use the default value
    create_iplimit_jails

    # Launching fail2ban
    if [[ $release == "alpine" ]]; then
        if [[ $(rc-service fail2ban status | grep -F 'status: started' -c) == 0 ]]; then
            rc-service fail2ban start
        else
            rc-service fail2ban restart
        fi
        rc-update add fail2ban
    else
        if ! systemctl is-active --quiet fail2ban; then
            systemctl start fail2ban
        else
            systemctl restart fail2ban
        fi
        systemctl enable fail2ban
    fi

    echo -e "${green}IP 限制已安装并配置完成！${plain}\n"
    before_show_menu
}

remove_iplimit() {
    echo -e "${green}\t1.${plain} 仅移除 IP 限制配置"
    echo -e "${green}\t2.${plain} 卸载 Fail2ban 和 IP 限制"
    echo -e "${green}\t0.${plain} 返回主菜单"
    read -rp "请选择: " num
    case "$num" in
    1)
        rm -f /etc/fail2ban/filter.d/3x-ipl.conf
        rm -f /etc/fail2ban/action.d/3x-ipl.conf
        rm -f /etc/fail2ban/jail.d/3x-ipl.conf
        if [[ $release == "alpine" ]]; then
            rc-service fail2ban restart
        else
            systemctl restart fail2ban
        fi
        echo -e "${green}IP 限制已移除！${plain}\n"
        before_show_menu
        ;;
    2)
        rm -rf /etc/fail2ban
        if [[ $release == "alpine" ]]; then
            rc-service fail2ban stop
        else
            systemctl stop fail2ban
        fi
        case "${release}" in
        ubuntu | debian | armbian)
            apt-get remove -y fail2ban
            apt-get purge -y fail2ban -y
            apt-get autoremove -y
            ;;
        fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol)
            dnf remove fail2ban -y
            dnf autoremove -y
            ;;
        centos)
            if [[ "${VERSION_ID}" =~ ^7 ]]; then    
                yum remove fail2ban -y
                yum autoremove -y
            else
                dnf remove fail2ban -y
                dnf autoremove -y
            fi
            ;;
        arch | manjaro | parch)
            pacman -Rns --noconfirm fail2ban
            ;;
        alpine)
            apk del fail2ban
            ;;
        *)
            echo -e "${red}不支持当前操作系统，请手动卸载 fail2ban。${plain}\n"
            exit 1
            ;;
        esac
        echo -e "${green}fail2ban 与 IP 限制已移除！${plain}\n"
        before_show_menu
        ;;
    0)
        show_menu
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        remove_iplimit
        ;;
    esac
}

show_banlog() {
    local system_log="/var/log/fail2ban.log"

    echo -e "${green}正在查看封禁日志……${plain}\n"

    if [[ $release == "alpine" ]]; then
        if [[ $(rc-service fail2ban status | grep -F 'status: started' -c) == 0 ]]; then
            echo -e "${red}fail2ban 服务未运行！${plain}\n"
            return 1
        fi
    else
        if ! systemctl is-active --quiet fail2ban; then
            echo -e "${red}fail2ban 服务未运行！${plain}\n"
            return 1
        fi
    fi

    if [[ -f "$system_log" ]]; then
        echo -e "${green}fail2ban.log 中最近的系统封禁记录：${plain}"
        grep "3x-ipl" "$system_log" | grep -E "Ban|Unban" | tail -n 10 || echo -e "${yellow}未发现最近的系统封禁记录${plain}"
        echo ""
    fi

    if [[ -f "${iplimit_banned_log_path}" ]]; then
        echo -e "${green}3X-IPL 封禁日志记录：${plain}"
        if [[ -s "${iplimit_banned_log_path}" ]]; then
            grep -v "INIT" "${iplimit_banned_log_path}" | tail -n 10 || echo -e "${yellow}未发现封禁记录${plain}"
        else
            echo -e "${yellow}封禁日志文件为空${plain}"
        fi
    else
        echo -e "${red}未找到封禁日志文件：${iplimit_banned_log_path}${plain}"
    fi

    echo -e "\n${green}当前 jail 状态：${plain}"
    fail2ban-client status 3x-ipl || echo -e "${yellow}无法获取 jail 状态${plain}"
}

create_iplimit_jails() {
    # Use default bantime if not passed => 30 minutes
    local bantime="${1:-30}"

    # Uncomment 'allowipv6 = auto' in fail2ban.conf
    sed -i 's/#allowipv6 = auto/allowipv6 = auto/g' /etc/fail2ban/fail2ban.conf

    # On Debian 12+ fail2ban's default backend should be changed to systemd
    if [[  "${release}" == "debian" && ${os_version} -ge 12 ]]; then
        sed -i '0,/action =/s/backend = auto/backend = systemd/' /etc/fail2ban/jail.conf
    fi

    cat << EOF > /etc/fail2ban/jail.d/3x-ipl.conf
[3x-ipl]
enabled=true
backend=auto
filter=3x-ipl
action=3x-ipl
logpath=${iplimit_log_path}
maxretry=2
findtime=32
bantime=${bantime}m
EOF

    cat << EOF > /etc/fail2ban/filter.d/3x-ipl.conf
[Definition]
datepattern = ^%%Y/%%m/%%d %%H:%%M:%%S
failregex   = \[LIMIT_IP\]\s*Email\s*=\s*<F-USER>.+</F-USER>\s*\|\|\s*Disconnecting OLD IP\s*=\s*<ADDR>\s*\|\|\s*Timestamp\s*=\s*\d+
ignoreregex =
EOF

    cat << EOF > /etc/fail2ban/action.d/3x-ipl.conf
[INCLUDES]
before = iptables-allports.conf

[Definition]
actionstart = <iptables> -N f2b-<name>
              <iptables> -A f2b-<name> -j <returntype>
              <iptables> -I <chain> -p <protocol> -j f2b-<name>

actionstop = <iptables> -D <chain> -p <protocol> -j f2b-<name>
             <actionflush>
             <iptables> -X f2b-<name>

actioncheck = <iptables> -n -L <chain> | grep -q 'f2b-<name>[ \t]'

actionban = <iptables> -I f2b-<name> 1 -s <ip> -j <blocktype>
            echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   BAN   [Email] = <F-USER> [IP] = <ip> banned for <bantime> seconds." >> ${iplimit_banned_log_path}

actionunban = <iptables> -D f2b-<name> -s <ip> -j <blocktype>
              echo "\$(date +"%%Y/%%m/%%d %%H:%%M:%%S")   UNBAN   [Email] = <F-USER> [IP] = <ip> unbanned." >> ${iplimit_banned_log_path}

[Init]
name = default
protocol = tcp
chain = INPUT
EOF

    echo -e "${green}IP 限制的 jail 文件已创建，封禁时长 ${bantime} 分钟。${plain}"
}

iplimit_remove_conflicts() {
    local jail_files=(
        /etc/fail2ban/jail.conf
        /etc/fail2ban/jail.local
    )

    for file in "${jail_files[@]}"; do
        # Check for [3x-ipl] config in jail file then remove it
        if test -f "${file}" && grep -qw '3x-ipl' ${file}; then
            sed -i "/\[3x-ipl\]/,/^$/d" ${file}
            echo -e "${yellow}正在清理 jail 中 [3x-ipl] 的冲突项（${file}）！${plain}\n"
        fi
    done
}

SSH_port_forwarding() {
    local URL_lists=(
        "https://api4.ipify.org"
		"https://ipv4.icanhazip.com"
		"https://v4.api.ipinfo.io/ip"
		"https://ipv4.myexternalip.com/raw"
		"https://4.ident.me"
		"https://check-host.net/ip"
    )
    local server_ip=""
    for ip_address in "${URL_lists[@]}"; do
        local response=$(curl -s -w "\n%{http_code}" --max-time 3 "${ip_address}" 2>/dev/null)
        local http_code=$(echo "$response" | tail -n1)
        local ip_result=$(echo "$response" | head -n-1 | tr -d '[:space:]')
        if [[ "${http_code}" == "200" && -n "${ip_result}" ]]; then
            server_ip="${ip_result}"
            break
        fi
    done

    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')
    local existing_listenIP=$(${xui_folder}/x-ui setting -getListen true | grep -Eo 'listenIP: .+' | awk '{print $2}')
    local existing_cert=$(${xui_folder}/x-ui setting -getCert true | grep -Eo 'cert: .+' | awk '{print $2}')
    local existing_key=$(${xui_folder}/x-ui setting -getCert true | grep -Eo 'key: .+' | awk '{print $2}')

    local config_listenIP=""
    local listen_choice=""

    if [[ -n "$existing_cert" && -n "$existing_key" ]]; then
        echo -e "${green}面板已通过 SSL 保护。${plain}"
        before_show_menu
    fi
    if [[ -z "$existing_cert" && -z "$existing_key" && (-z "$existing_listenIP" || "$existing_listenIP" == "0.0.0.0") ]]; then
        echo -e "\n${red}警告：未找到证书和密钥！面板不安全。${plain}"
        echo "请获取证书或设置 SSH 端口转发。"
    fi

    if [[ -n "$existing_listenIP" && "$existing_listenIP" != "0.0.0.0" && (-z "$existing_cert" && -z "$existing_key") ]]; then
        echo -e "\n${green}当前 SSH 端口转发配置：${plain}"
        echo -e "标准 SSH 命令："
        echo -e "${yellow}ssh -L 2222:${existing_listenIP}:${existing_port} root@${server_ip}${plain}"
        echo -e "\n如果使用 SSH 密钥："
        echo -e "${yellow}ssh -i <sshkeypath> -L 2222:${existing_listenIP}:${existing_port} root@${server_ip}${plain}"
        echo -e "\n连接后访问面板地址："
        echo -e "${yellow}http://localhost:2222${existing_webBasePath}${plain}"
    fi

    echo -e "\n请选择操作:"
    echo -e "${green}1.${plain} 设置监听 IP"
    echo -e "${green}2.${plain} 清除监听 IP"
    echo -e "${green}0.${plain} 返回主菜单"
    read -rp "请选择: " num

    case "$num" in
    1)
        if [[ -z "$existing_listenIP" || "$existing_listenIP" == "0.0.0.0" ]]; then
            echo -e "\n未配置监听 IP。请选择:"
            echo -e "1. 使用默认 IP (127.0.0.1)"
            echo -e "2. 设置自定义 IP"
            read -rp "请选择（1 或 2）: " listen_choice

            config_listenIP="127.0.0.1"
            [[ "$listen_choice" == "2" ]] && read -rp "请输入要监听的 IP：" config_listenIP

            ${xui_folder}/x-ui setting -listenIP "${config_listenIP}" >/dev/null 2>&1
            echo -e "${green}监听 IP 已设为 ${config_listenIP}。${plain}"
            echo -e "\n${green}SSH 端口转发配置：${plain}"
            echo -e "标准 SSH 命令："
            echo -e "${yellow}ssh -L 2222:${config_listenIP}:${existing_port} root@${server_ip}${plain}"
            echo -e "\n如果使用 SSH 密钥："
            echo -e "${yellow}ssh -i <sshkeypath> -L 2222:${config_listenIP}:${existing_port} root@${server_ip}${plain}"
            echo -e "\n连接后访问面板地址："
            echo -e "${yellow}http://localhost:2222${existing_webBasePath}${plain}"
            restart
        else
            config_listenIP="${existing_listenIP}"
            echo -e "${green}当前监听 IP 已经是 ${config_listenIP}。${plain}"
        fi
        ;;
    2)
        ${xui_folder}/x-ui setting -listenIP 0.0.0.0 >/dev/null 2>&1
        echo -e "${green}监听 IP 已清除。${plain}"
        restart
        ;;
    0)
        show_menu
        ;;
    *)
        echo -e "${red}无效选项，请选择有效数字。${plain}\n"
        SSH_port_forwarding
        ;;
    esac
}

# ═══════════════════════════════════════════════
# 添加域名：自动签发 SSL 证书 + 生成 nginx 反代配置
# 用法: x-ui add-domain <域名> [上游地址]
# 示例: x-ui add-domain example.com
# 示例: x-ui add-domain example.com 127.0.0.1:8080
# ═══════════════════════════════════════════════
add_domain() {
    local domain="$1"
    local upstream="${2:-127.0.0.1:$(/usr/local/x-ui/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')}"

    if [[ -z "$domain" ]]; then
        LOGE "用法: x-ui add-domain <域名> [上游地址]"
        return 1
    fi

    if ! is_domain "$domain"; then
        LOGE "无效的域名格式: ${domain}"
        return 1
    fi

    # 1. 确保 acme.sh 已安装
    if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
        LOGI "acme.sh 未安装，正在安装..."
        cd ~ || return 1
        curl -s https://get.acme.sh | sh
        if [ $? -ne 0 ]; then
            LOGE "acme.sh 安装失败"
            return 1
        fi
    fi

    # 2. 检测 nginx，如没有全局 ACME 配置则添加
    if command -v nginx &>/dev/null; then
        local acme_conf="/etc/nginx/conf.d/00-acme-challenge.conf"
        if [ ! -f "$acme_conf" ]; then
            LOGI "添加全局 ACME 验证配置..."
            mkdir -p /var/www/acme-challenge
            cat > "$acme_conf" << 'EOF'
server {
    listen 80;
    server_name _;
    location /.well-known/acme-challenge/ {
        alias /var/www/acme-challenge/;
    }
    location / { return 404; }
}
EOF
            nginx -t && systemctl reload nginx
            LOGI "全局 ACME 验证配置已添加"
        fi
    fi

    # 3. 通过 webroot 签发证书
    local acme_root="/var/www/acme-challenge"
    local acme_ecc_dir="${HOME}/.acme.sh/${domain}_ecc"
    local acme_rsa_dir="${HOME}/.acme.sh/${domain}"

    # 清理残留条目
    if ~/.acme.sh/acme.sh --list 2>/dev/null | awk '{print $1}' | grep -Fxq "${domain}"; then
        if [[ ! -f "${acme_ecc_dir}/${domain}.key" ]] && [[ ! -f "${acme_rsa_dir}/${domain}.key" ]]; then
            LOGW "检测到 ${domain} 的残留 acme.sh 条目，清理中..."
            rm -rf "${acme_ecc_dir}" 2>/dev/null
            rm -rf "${acme_rsa_dir}" 2>/dev/null
        fi
    fi

    mkdir -p /root/cert/${domain}

    echo ""
    LOGI "正在为 ${domain} 签发 SSL 证书..."
    if [ -d "${acme_root}" ]; then
        ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force >/dev/null 2>&1
        if ~/.acme.sh/acme.sh --issue -d ${domain} --webroot "${acme_root}" --force; then
            LOGI "SSL 证书签发成功！"
        else
            LOGE "证书签发失败，尝试 standalone 模式..."
            LOGE "请确保端口 80 未被占用，或先添加全局 ACME 配置。"
            return 1
        fi
    else
        LOGE "webroot 目录 ${acme_root} 不存在"
        return 1
    fi

    # 4. 安装证书到 /root/cert/
    ~/.acme.sh/acme.sh --install-cert -d ${domain} \
        --key-file /root/cert/${domain}/privkey.pem \
        --fullchain-file /root/cert/${domain}/fullchain.pem

    # 5. 设置证书到面板
    if [ -f "/root/cert/${domain}/fullchain.pem" ]; then
        /usr/local/x-ui/x-ui cert -webCert "/root/cert/${domain}/fullchain.pem" -webCertKey "/root/cert/${domain}/privkey.pem"
        LOGI "面板证书已更新为 ${domain}"
    fi

    # 6. 生成 nginx 反代配置
    if command -v nginx &>/dev/null; then
        local site_conf="/etc/nginx/sites-enabled/${domain}"
        if [ -f "$site_conf" ]; then
            LOGW "nginx 配置已存在: ${site_conf}，跳过。"
        else
            local panel_port=$(/usr/local/x-ui/x-ui setting -show true | grep -Eo '(port|端口): .+' | awk '{print $2}')
            local web_base_path=$(/usr/local/x-ui/x-ui setting -show true | grep -Eo '(webBasePath|访问路径): .+' | awk '{print $2}')

            cat > "$site_conf" << NGINXEOF
server {
    listen 80;
    server_name ${domain};
    location /.well-known/acme-challenge/ { alias /var/www/acme-challenge/; }
    location / { return 301 https://\$host\$request_uri; }
}
server {
    listen 443 ssl http2;
    server_name ${domain};
    ssl_certificate /root/cert/${domain}/fullchain.pem;
    ssl_certificate_key /root/cert/${domain}/privkey.pem;
    client_max_body_size 100M;
    location / {
        proxy_pass https://127.0.0.1:${panel_port};
        proxy_ssl_verify off;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }
}
NGINXEOF
            if nginx -t 2>/dev/null; then
                systemctl reload nginx 2>/dev/null || true
                LOGI "nginx 反代配置已生成: ${site_conf}"
            else
                LOGE "nginx 配置测试失败"
                rm -f "$site_conf"
                return 1
            fi
        fi
    fi

    # 7. 重启面板
    systemctl restart x-ui 2>/dev/null || rc-service x-ui restart 2>/dev/null
    LOGI "面板已重启"

    echo ""
    echo -e "${green}═══════════════════════════════════════════${plain}"
    echo -e "${green}  域名配置完成！${plain}"
    echo -e "${green}  https://${domain}/${web_base_path}${plain}"
    echo -e "${green}═══════════════════════════════════════════${plain}"
}

show_usage() {
    echo -e "┌────────────────────────────────────────────────────────────────┐
│  ${blue}x-ui 控制菜单使用说明（子命令）:${plain}                       │
│                                                                │
│  ${blue}x-ui${plain}                       - 面板管理脚本          │
│  ${blue}x-ui start${plain}                 - 启动面板                            │
│  ${blue}x-ui stop${plain}                  - 停止面板                             │
│  ${blue}x-ui restart${plain}               - 重启面板                          │
|  ${blue}x-ui restart-xray${plain}          - 重启 Xray                     │
│  ${blue}x-ui status${plain}                - 运行状态                   │
│  ${blue}x-ui settings${plain}              - 当前设置                 │
│  ${blue}x-ui enable${plain}                - 开启开机自启   │
│  ${blue}x-ui disable${plain}               - 关闭开机自启  │
│  ${blue}x-ui log${plain}                   - 查看日志                       │
│  ${blue}x-ui banlog${plain}                - 查看 fail2ban 封禁日志          │
│  ${blue}x-ui update${plain}                - 更新面板                           │
│  ${blue}x-ui update-all-geofiles${plain}   - 更新全部 GEO 文件             │
│  ${blue}x-ui legacy${plain}                - 旧版安装                   │
│  ${blue}x-ui install${plain}               - 安装面板                          │
│  ${blue}x-ui uninstall${plain}             - 卸载面板                        │
│  ${blue}x-ui add-domain${plain}            - 添加域名（SSL + nginx 反代）   │
└────────────────────────────────────────────────────────────────┘"
}

show_menu() {
    echo -e "
╔────────────────────────────────────────────────╗
│   ${green}XX-UI 面板管理脚本${plain}                │
│   ${green}0.${plain} 退出脚本                               │
│────────────────────────────────────────────────│
│   ${green}1.${plain} 安装面板                                   │
│   ${green}2.${plain} 更新面板                                    │
│   ${green}3.${plain} 更新菜单                               │
│   ${green}4.${plain} 旧版安装                            │
│   ${green}5.${plain} 卸载面板                                 │
│────────────────────────────────────────────────│
│   ${green}6.${plain} 重置用户名和密码                 │
│   ${green}7.${plain} 重置 Web 基础路径                       │
│   ${green}8.${plain} 重置面板设置                            │
│   ${green}9.${plain} 修改面板端口                               │
│  ${green}10.${plain} 查看当前设置                     │
│────────────────────────────────────────────────│
│  ${green}11.${plain} 启动面板                                     │
│  ${green}12.${plain} 停止面板                                      │
│  ${green}13.${plain} 重启面板                                   │
|  ${green}14.${plain} 重启 Xray                              │
│  ${green}15.${plain} 检查运行状态                              │
│  ${green}16.${plain} 日志管理                           │
│────────────────────────────────────────────────│
│  ${green}17.${plain} 启用开机自启                          │
│  ${green}18.${plain} 禁用开机自启                         │
│────────────────────────────────────────────────│
│  ${green}19.${plain} SSL 证书管理                │
│  ${green}20.${plain} Cloudflare SSL 证书                │
│  ${green}21.${plain} IP 限制管理                       │
│  ${green}22.${plain} 防火墙管理                       │
│  ${green}23.${plain} SSH 端口转发管理            │
│────────────────────────────────────────────────│
│  ${green}24.${plain} 开启 BBR                                │
│  ${green}25.${plain} 更新 GEO 文件                          │
│  ${green}26.${plain} Speedtest 网络测速                        │
╚────────────────────────────────────────────────╝
"
    show_status
    echo && read -rp "请输入选择 [0-26]: " num

    case "${num}" in
    0)
        exit 0
        ;;
    1)
        check_uninstall && install
        ;;
    2)
        check_install && update
        ;;
    3)
        check_install && update_menu
        ;;
    4)
        check_install && legacy_version
        ;;
    5)
        check_install && uninstall
        ;;
    6)
        check_install && reset_user
        ;;
    7)
        check_install && reset_webbasepath
        ;;
    8)
        check_install && reset_config
        ;;
    9)
        check_install && set_port
        ;;
    10)
        check_install && check_config
        ;;
    11)
        check_install && start
        ;;
    12)
        check_install && stop
        ;;
    13)
        check_install && restart
        ;;
    14)
        check_install && restart_xray
        ;;
    15)
        check_install && status
        ;;
    16)
        check_install && show_log
        ;;
    17)
        check_install && enable
        ;;
    18)
        check_install && disable
        ;;
    19)
        ssl_cert_issue_main
        ;;
    20)
        ssl_cert_issue_CF
        ;;
    21)
        iplimit_main
        ;;
    22)
        firewall_menu
        ;;
    23)
        SSH_port_forwarding
        ;;
    24)
        bbr_menu
        ;;
    25)
        update_geo
        ;;
    26)
        run_speedtest
        ;;
    *)
        LOGE "请输入正确的数字 [0-26]"
        ;;
    esac
}

if [[ $# > 0 ]]; then
    case $1 in
    "start")
        check_install 0 && start 0
        ;;
    "stop")
        check_install 0 && stop 0
        ;;
    "restart")
        check_install 0 && restart 0
        ;;
    "restart-xray")
        check_install 0 && restart_xray 0
        ;;
    "status")
        check_install 0 && status 0
        ;;
    "settings")
        check_install 0 && check_config 0
        ;;
    "enable")
        check_install 0 && enable 0
        ;;
    "disable")
        check_install 0 && disable 0
        ;;
    "log")
        check_install 0 && show_log 0
        ;;
    "banlog")
        check_install 0 && show_banlog 0
        ;;
    "update")
        check_install 0 && update 0
        ;;
    "legacy")
        check_install 0 && legacy_version 0
        ;;
    "install")
        check_uninstall 0 && install 0
        ;;
    "uninstall")
        check_install 0 && uninstall 0
        ;;
    "add-domain")
        if [ $# -lt 2 ]; then
            LOGE "用法: x-ui add-domain <域名> [上游地址]"
            LOGE "示例: x-ui add-domain example.com"
            LOGE "示例: x-ui add-domain example.com 127.0.0.1:8080"
            LOGE "说明: 自动签发 SSL 证书 + 生成 nginx 反代配置"
            exit 1
        fi
        check_install 0 && add_domain "$2" "$3" 0
        ;;
    "update-all-geofiles")
        check_install 0 && update_all_geofiles 0 && restart 0
        ;;
    *) show_usage ;;
    esac
else
    show_menu
fi
