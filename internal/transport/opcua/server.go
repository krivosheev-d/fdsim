package opcua

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
)

func init() {
	transport.RegisterDriver("opcua", NewServer)
}

type NodeBinding struct {
	ChannelID  string `json:"channel_id"`
	Target     string `json:"target"`      // "input" или "output"
	NodeID     string `json:"node_id"`     // например, "ns=2;s=Furnace.Temp"
	BrowseName string `json:"browse_name"` // имя узла в дереве OPC UA
	DataType   string `json:"data_type"`   // "float32", "int16", "uint16", "bool"
	Access     string `json:"access"`      // "ro", "rw", "wo"
}

type ServerConfig struct {
	Host         string        `json:"host"`          // например, "0.0.0.0"
	Port         int           `json:"port"`          // например, 4840
	NamespaceURI string        `json:"namespace_uri"` // например, "urn:fdsim:plc_01"
	Bindings     []NodeBinding `json:"bindings"`
}

type compiledBinding struct {
	channelIdx processimage.ChannelIndex
	isInput    bool
	nodeID     *ua.NodeID
	browseName string
	dataType   string
	canRead    bool
	canWrite   bool
}

type Server struct {
	cfg      ServerConfig
	pi       *processimage.ProcessImage
	bindings []compiledBinding
}

func NewServer(rawCfg json.RawMessage, pi *processimage.ProcessImage) (transport.Driver, error) {
	var cfg ServerConfig
	dec := json.NewDecoder(bytes.NewReader(rawCfg))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("invalid opcua config: %w", err)
	}
	if cfg.Host == "" {
		cfg.Host = "0.0.0.0"
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("opcua: valid port (1..65535) is required")
	}
	if cfg.NamespaceURI == "" {
		cfg.NamespaceURI = "urn:fdsim:server"
	}

	seenNodes := make(map[string]struct{}, len(cfg.Bindings))
	compiled := make([]compiledBinding, 0, len(cfg.Bindings))

	for _, b := range cfg.Bindings {
		idx, ok := pi.Resolve(b.ChannelID)
		if !ok {
			return nil, fmt.Errorf("opcua binding references unknown channel: %s", b.ChannelID)
		}

		target := b.Target
		if target == "" {
			target = "output"
		}
		if target != "input" && target != "output" {
			return nil, fmt.Errorf("opcua binding for %s: invalid target %q", b.ChannelID, b.Target)
		}

		if b.Access != "ro" && b.Access != "rw" && b.Access != "wo" {
			return nil, fmt.Errorf("opcua binding for %s: invalid access %q", b.ChannelID, b.Access)
		}
		if (b.Access == "rw" || b.Access == "wo") && target != "input" {
			return nil, fmt.Errorf("opcua binding for %s: writable node must target 'input'", b.ChannelID)
		}

		switch b.DataType {
		case "float32", "int16", "uint16", "bool":
		default:
			return nil, fmt.Errorf("opcua binding for %s: unsupported data_type %q", b.ChannelID, b.DataType)
		}

		nid, err := ua.ParseNodeID(b.NodeID)
		if err != nil {
			return nil, fmt.Errorf("opcua binding for %s: invalid node_id %q: %w", b.ChannelID, b.NodeID, err)
		}
		if _, dup := seenNodes[nid.String()]; dup {
			return nil, fmt.Errorf("opcua duplicate node_id: %s", nid.String())
		}
		seenNodes[nid.String()] = struct{}{}

		browseName := b.BrowseName
		if browseName == "" {
			browseName = b.ChannelID
		}

		compiled = append(compiled, compiledBinding{
			channelIdx: idx,
			isInput:    target == "input",
			nodeID:     nid,
			browseName: browseName,
			dataType:   b.DataType,
			canRead:    b.Access == "ro" || b.Access == "rw",
			canWrite:   b.Access == "rw" || b.Access == "wo",
		})
	}

	return &Server{
		cfg:      cfg,
		pi:       pi,
		bindings: compiled,
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	srv := server.New(
		server.EndPoint(s.cfg.Host, s.cfg.Port),
		server.EnableSecurity("None", ua.MessageSecurityModeNone),
		server.EnableAuthMode(ua.UserTokenTypeAnonymous),
	)

	// Подменяем последний зарегистрированный неймспейс на нашу потокобезопасную обертку
	baseNS := server.NewNameSpace(s.cfg.NamespaceURI)
	byNodeID := make(map[string]compiledBinding, len(s.bindings))

	safeNS := &threadSafeNamespace{
		NodeNameSpace: baseNS,
		byNodeID:      byNodeID,
		pi:            s.pi,
	}
	srv.AddNamespace(safeNS)

	for _, b := range s.bindings {
		binding := b
		nid := ua.NewStringNodeID(safeNS.ID(), binding.nodeID.StringID())
		byNodeID[nid.String()] = binding

		dynamicValueFunc := func() *ua.DataValue {
			if !binding.canRead {
				return &ua.DataValue{
					EncodingMask: ua.DataValueStatusCode,
					Status:       ua.StatusBadUserAccessDenied,
				}
			}
			val := s.readSingle(binding.channelIdx, binding.isInput)
			variant, err := toVariant(val, binding.dataType)
			if err != nil {
				return &ua.DataValue{
					EncodingMask: ua.DataValueStatusCode,
					Status:       ua.StatusBadInternalError,
				}
			}
			return &ua.DataValue{
				EncodingMask:    ua.DataValueValue | ua.DataValueStatusCode | ua.DataValueSourceTimestamp,
				Value:           variant,
				Status:          ua.StatusOK,
				SourceTimestamp: time.Now(),
			}
		}

		attrs := server.Attributes{
			ua.AttributeIDNodeClass:   server.DataValueFromValue(int32(ua.NodeClassVariable)),
			ua.AttributeIDBrowseName:  server.DataValueFromValue(&ua.QualifiedName{NamespaceIndex: safeNS.ID(), Name: binding.browseName}),
			ua.AttributeIDDisplayName: server.DataValueFromValue(ua.NewLocalizedText(binding.browseName)),
		}
		node := server.NewNode(nid, attrs, nil, dynamicValueFunc)
		baseNS.AddNode(node)
	}

	if err := srv.Start(ctx); err != nil {
		return fmt.Errorf("start opcua server: %w", err)
	}
	slog.Info("opcua server listening", "host", s.cfg.Host, "port", s.cfg.Port, "namespace", s.cfg.NamespaceURI, "ns_id", safeNS.ID())

	<-ctx.Done()
	slog.Info("stopping opcua server")
	return srv.Close()
}

func (s *Server) registerNodes(ns *server.NodeNameSpace) error {
	objectsNode := ns.Objects()

	for _, b := range s.bindings {
		binding := b // фиксируем копию для замыкания

		// Читаем текущее значение из ProcessImage по запросу клиента или подписки
		resolver := func() *ua.DataValue {
			if !binding.canRead {
				return &ua.DataValue{
					EncodingMask: ua.DataValueStatusCode,
					Status:       ua.StatusBadUserAccessDenied,
				}
			}

			val := s.readSingle(binding.channelIdx, binding.isInput)
			variant, err := toVariant(val, binding.dataType)
			if err != nil {
				return &ua.DataValue{
					EncodingMask: ua.DataValueStatusCode,
					Status:       ua.StatusBadInternalError,
				}
			}

			now := time.Now()
			return &ua.DataValue{
				EncodingMask:    ua.DataValueValue | ua.DataValueStatusCode | ua.DataValueSourceTimestamp,
				Value:           variant,
				Status:          ua.StatusOK,
				SourceTimestamp: now,
			}
		}

		nodeID := ua.NewStringNodeID(ns.ID(), binding.nodeID.StringID())

		node := server.NewNode(
			nodeID,
			map[ua.AttributeID]*ua.DataValue{
				ua.AttributeIDNodeClass:   newAttrValue(int32(ua.NodeClassVariable)),
				ua.AttributeIDBrowseName:  newAttrValue(&ua.QualifiedName{NamespaceIndex: ns.ID(), Name: binding.browseName}),
				ua.AttributeIDDisplayName: newAttrValue(ua.NewLocalizedText(binding.browseName)),
				ua.AttributeIDDataType:    newAttrValue(uaDataTypeID(binding.dataType)),
				ua.AttributeIDAccessLevel: newAttrValue(uaAccessLevel(binding.canRead, binding.canWrite)),
			},
			nil,
			resolver,
		)

		ns.AddNode(node)
		objectsNode.AddRef(node, id.HasComponent, true)
	}

	return nil
}

func newAttrValue(v any) *ua.DataValue {
	return &ua.DataValue{
		EncodingMask: ua.DataValueValue | ua.DataValueStatusCode,
		Value:        ua.MustVariant(v),
		Status:       ua.StatusOK,
	}
}

func (s *Server) readSingle(idx processimage.ChannelIndex, isInput bool) float64 {
	var dst [1]float64
	s.pi.ReadBatch([]processimage.ChannelIndex{idx}, []bool{isInput}, dst[:])
	return dst[0]
}

func toVariant(val float64, dataType string) (*ua.Variant, error) {
	switch dataType {
	case "float32":
		return ua.NewVariant(float32(val))
	case "int16":
		return ua.NewVariant(int16(val))
	case "uint16":
		return ua.NewVariant(uint16(val))
	case "bool":
		return ua.NewVariant(val != 0)
	default:
		return nil, fmt.Errorf("unsupported data type: %s", dataType)
	}
}

func uaDataTypeID(dataType string) *ua.NodeID {
	switch dataType {
	case "float32":
		return ua.NewNumericNodeID(0, id.Float)
	case "int16":
		return ua.NewNumericNodeID(0, id.Int16)
	case "uint16":
		return ua.NewNumericNodeID(0, id.UInt16)
	case "bool":
		return ua.NewNumericNodeID(0, id.Boolean)
	default:
		return ua.NewNumericNodeID(0, id.BaseDataType)
	}
}

func uaAccessLevel(canRead, canWrite bool) byte {
	var lvl byte
	if canRead {
		lvl |= byte(ua.AccessLevelTypeCurrentRead)
	}
	if canWrite {
		lvl |= byte(ua.AccessLevelTypeCurrentWrite)
	}
	return lvl
}

func fromVariant(v *ua.Variant, expectedType string) (float64, error) {
	if v == nil {
		return 0, fmt.Errorf("nil variant")
	}
	switch expectedType {
	case "float32":
		val, ok := v.Value().(float32)
		if !ok {
			return 0, fmt.Errorf("expected Float (float32), got %T", v.Value())
		}
		return float64(val), nil
	case "int16":
		val, ok := v.Value().(int16)
		if !ok {
			return 0, fmt.Errorf("expected Int16, got %T", v.Value())
		}
		return float64(val), nil
	case "uint16":
		val, ok := v.Value().(uint16)
		if !ok {
			return 0, fmt.Errorf("expected UInt16, got %T", v.Value())
		}
		return float64(val), nil
	case "bool":
		val, ok := v.Value().(bool)
		if !ok {
			return 0, fmt.Errorf("expected Boolean, got %T", v.Value())
		}
		if val {
			return 1.0, nil
		}
		return 0.0, nil
	default:
		return 0, fmt.Errorf("unsupported type: %s", expectedType)
	}
}

// threadSafeNamespace оборачивает *server.NodeNameSpace и защищает доступ к узлам мьютексом,
// а при записи значения клиентом сразу транслирует его в ProcessImage.
type threadSafeNamespace struct {
	*server.NodeNameSpace
	mu       sync.Mutex
	byNodeID map[string]compiledBinding
	pi       *processimage.ProcessImage
}

func (t *threadSafeNamespace) Attribute(id *ua.NodeID, attr ua.AttributeID) *ua.DataValue {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.NodeNameSpace.Attribute(id, attr)
}

func (t *threadSafeNamespace) SetAttribute(id *ua.NodeID, attr ua.AttributeID, val *ua.DataValue) ua.StatusCode {
	t.mu.Lock()
	defer t.mu.Unlock()

	if id != nil && attr == ua.AttributeIDValue {
		if b, ok := t.byNodeID[id.String()]; ok {
			if !b.canWrite {
				return ua.StatusBadUserAccessDenied
			}
			if val == nil || val.Value == nil {
				return ua.StatusBadTypeMismatch
			}
			parsed, err := fromVariant(val.Value, b.dataType)
			if err != nil {
				return ua.StatusBadTypeMismatch
			}
			t.pi.WriteInput(b.channelIdx, parsed)
			return ua.StatusOK
		}
	}

	return t.NodeNameSpace.SetAttribute(id, attr, val)
}
