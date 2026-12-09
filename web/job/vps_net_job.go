package job

import (
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/web/service"
)

// VPSNetSampleJob 每分钟采一次整机网卡流量，累加到当前计费周期。
//
// 采样本身是「差分」：只把上次采样到现在新增的字节加进去，
// 所以频率只影响精度（重启检测的回绕判定），不会重复计数。
type VPSNetSampleJob struct{}

// NewVPSNetSampleJob 创建任务实例。
func NewVPSNetSampleJob() *VPSNetSampleJob {
	return new(VPSNetSampleJob)
}

// Run 采一次样并落盘。
func (j *VPSNetSampleJob) Run() {
	if _, err := service.SampleVPSNet(); err != nil {
		logger.Debug("[vps-net] 整机流量采样失败: ", err)
	}
}
