package mqtt

import (
	"fmt"
	"time"

	spb "github.com/otfabric/go-sparkplugb/proto"
	"google.golang.org/protobuf/proto"
)

const (
	rebirthMetricName  = "Node Control/Rebirth"
	rebirthMetricAlias = uint64(0)
)

func buildNDeathPayload(bdSeq uint64) ([]byte, error) {
	now := uint64(time.Now().UnixMilli())
	dt := uint32(spb.DataType_Int64)
	name := "bdSeq"

	payload := &spb.Payload{
		Timestamp: &now,
		Metrics: []*spb.Payload_Metric{
			{
				Name:      &name,
				Timestamp: &now,
				Datatype:  &dt,
				Value:     &spb.Payload_Metric_LongValue{LongValue: bdSeq},
			},
		},
	}
	return proto.Marshal(payload)
}

func buildNBirthPayload(seq, bdSeq uint64, bindings []compiledBinding, values []float64, useAliases bool) ([]byte, error) {
	now := uint64(time.Now().UnixMilli())
	metrics := make([]*spb.Payload_Metric, 0, len(bindings)+2)

	// 1. Обязательная метрика bdSeq
	bdSeqName := "bdSeq"
	bdSeqType := uint32(spb.DataType_Int64)
	metrics = append(metrics, &spb.Payload_Metric{
		Name:      &bdSeqName,
		Timestamp: &now,
		Datatype:  &bdSeqType,
		Value:     &spb.Payload_Metric_LongValue{LongValue: bdSeq},
	})

	// 2. Системная команда Node Control/Rebirth
	rebirthName := rebirthMetricName
	rebirthType := uint32(spb.DataType_Boolean)
	rebirthM := &spb.Payload_Metric{
		Name:      &rebirthName,
		Timestamp: &now,
		Datatype:  &rebirthType,
		Value:     &spb.Payload_Metric_BooleanValue{BooleanValue: false},
	}
	if useAliases {
		alias := rebirthMetricAlias
		rebirthM.Alias = &alias
	}
	metrics = append(metrics, rebirthM)

	// 3. Пользовательские метрики уровня EoN Node (deviceID == "")
	for i, b := range bindings {
		if b.deviceID != "" || !b.canRead {
			continue
		}
		m, err := makeMetric(b, values[i], now, true, useAliases)
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, m)
	}

	payload := &spb.Payload{
		Timestamp: &now,
		Seq:       &seq,
		Metrics:   metrics,
	}
	return proto.Marshal(payload)
}

func buildDBirthPayload(seq uint64, deviceID string, bindings []compiledBinding, values []float64, useAliases bool) ([]byte, error) {
	now := uint64(time.Now().UnixMilli())
	metrics := make([]*spb.Payload_Metric, 0)

	for i, b := range bindings {
		if b.deviceID != deviceID || !b.canRead {
			continue
		}
		m, err := makeMetric(b, values[i], now, true, useAliases)
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, m)
	}

	payload := &spb.Payload{
		Timestamp: &now,
		Seq:       &seq,
		Metrics:   metrics,
	}
	return proto.Marshal(payload)
}

func buildDDeathPayload(seq uint64) ([]byte, error) {
	now := uint64(time.Now().UnixMilli())
	payload := &spb.Payload{
		Timestamp: &now,
		Seq:       &seq,
	}
	return proto.Marshal(payload)
}

func buildDataPayload(seq uint64, items []metricSample, useAliases bool) ([]byte, error) {
	now := uint64(time.Now().UnixMilli())
	metrics := make([]*spb.Payload_Metric, 0, len(items))

	for _, item := range items {
		m, err := makeMetric(item.binding, item.value, now, false, useAliases)
		if err != nil {
			return nil, err
		}
		metrics = append(metrics, m)
	}

	payload := &spb.Payload{
		Timestamp: &now,
		Seq:       &seq,
		Metrics:   metrics,
	}
	return proto.Marshal(payload)
}

type metricSample struct {
	binding compiledBinding
	value   float64
}

func makeMetric(b compiledBinding, val float64, ts uint64, isBirth bool, useAliases bool) (*spb.Payload_Metric, error) {
	m := &spb.Payload_Metric{
		Timestamp: &ts,
	}

	// В BIRTH передаём и Name, и Alias. В DATA при useAliases=true — только Alias.
	if isBirth || !useAliases {
		name := b.metricName
		m.Name = &name
	}
	if useAliases {
		alias := b.alias
		m.Alias = &alias
	}

	switch b.dataType {
	case "float32":
		dt := uint32(spb.DataType_Float)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_FloatValue{FloatValue: float32(val)}
	case "float64":
		dt := uint32(spb.DataType_Double)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_DoubleValue{DoubleValue: val}
	case "int16":
		dt := uint32(spb.DataType_Int16)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_IntValue{IntValue: uint32(int16(val))}
	case "int32":
		dt := uint32(spb.DataType_Int32)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_IntValue{IntValue: uint32(int32(val))}
	case "uint16":
		dt := uint32(spb.DataType_UInt16)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_IntValue{IntValue: uint32(uint16(val))}
	case "uint32":
		dt := uint32(spb.DataType_UInt32)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_IntValue{IntValue: uint32(val)}
	case "bool":
		dt := uint32(spb.DataType_Boolean)
		m.Datatype = &dt
		m.Value = &spb.Payload_Metric_BooleanValue{BooleanValue: val != 0}
	default:
		return nil, fmt.Errorf("unsupported data type: %s", b.dataType)
	}

	return m, nil
}

func extractMetricValue(m *spb.Payload_Metric, expectedType string) (float64, error) {
	switch expectedType {
	case "float32":
		v, ok := m.Value.(*spb.Payload_Metric_FloatValue)
		if !ok {
			return 0, fmt.Errorf("expected FloatValue, got %T", m.Value)
		}
		return float64(v.FloatValue), nil
	case "float64":
		v, ok := m.Value.(*spb.Payload_Metric_DoubleValue)
		if !ok {
			return 0, fmt.Errorf("expected DoubleValue, got %T", m.Value)
		}
		return v.DoubleValue, nil
	case "int16":
		v, ok := m.Value.(*spb.Payload_Metric_IntValue)
		if !ok {
			return 0, fmt.Errorf("expected IntValue, got %T", m.Value)
		}
		return float64(int16(v.IntValue)), nil
	case "int32":
		v, ok := m.Value.(*spb.Payload_Metric_IntValue)
		if !ok {
			return 0, fmt.Errorf("expected IntValue, got %T", m.Value)
		}
		return float64(int32(v.IntValue)), nil
	case "uint16":
		v, ok := m.Value.(*spb.Payload_Metric_IntValue)
		if !ok {
			return 0, fmt.Errorf("expected IntValue, got %T", m.Value)
		}
		return float64(uint16(v.IntValue)), nil
	case "uint32":
		v, ok := m.Value.(*spb.Payload_Metric_IntValue)
		if !ok {
			return 0, fmt.Errorf("expected IntValue, got %T", m.Value)
		}
		return float64(v.IntValue), nil
	case "bool":
		v, ok := m.Value.(*spb.Payload_Metric_BooleanValue)
		if !ok {
			return 0, fmt.Errorf("expected BooleanValue, got %T", m.Value)
		}
		if v.BooleanValue {
			return 1.0, nil
		}
		return 0.0, nil
	default:
		return 0, fmt.Errorf("unsupported type: %s", expectedType)
	}
}
