#!/bin/sh

# 检查环境变量
if [ -z "$P_NAME" ] || [ -z "$P_BIN" ]; then
    echo "Error: P_NAME or P_BIN not set"
    exit 1
fi

# 切换目录
cd "/${P_NAME}/" || { echo "Failed to cd to /${P_NAME}/"; exit 1; }

# 仅归档非空的控制台日志
mkdir -p storage/logs || { echo "Failed to create logs dir"; exit 1; }
if [ -s storage/logs/c.log ]; then
    mv storage/logs/c.log "storage/logs/c_$(date '+%Y%m%d%H%M%S').log" || { echo "Failed to rename log"; exit 1; }
fi

# 只接受非负整数，未设置或非法时使用默认值
log_limit() {
    case "$1" in
        ''|*[!0-9]*) echo "$2" ;;
        *) echo "$1" ;;
    esac
}

max_age=$(log_limit "$LOG_CONSOLE_MAX_AGE_DAYS" 30)
max_files=$(log_limit "$LOG_CONSOLE_MAX_FILES" 10)

if [ "$max_age" -gt 0 ]; then
    find storage/logs -maxdepth 1 -type f -name 'c_*.log' -mtime "+${max_age}" -delete
fi

# 通配符按文件名升序展开，位置参数中只保留最新的 N 个普通文件
if [ "$max_files" -gt 0 ]; then
    set --
    for log in storage/logs/c_*.log; do
        [ -f "$log" ] && [ ! -L "$log" ] || continue
        set -- "$@" "$log"
        if [ "$#" -gt "$max_files" ]; then
            rm -f "$1"
            shift
        fi
    done
fi

# 关闭文件记录时让服务直接接收容器信号
case "${LOG_CONSOLE_FILE_ENABLED:-true}" in
    0|[Ff][Aa][Ll][Ss][Ee]) exec "/${P_NAME}/${P_BIN}" run ;;
esac

# 运行程序并记录日志到 c.log
"/${P_NAME}/${P_BIN}" run 2>&1 | tee storage/logs/c.log
