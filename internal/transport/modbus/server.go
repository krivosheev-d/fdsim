package modbus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/simonvetter/modbus"

	"github.com/krivosheev-d/fdsim/internal/processimage"
	"github.com/krivosheev-d/fdsim/internal/transport"
)

func init() {
	transport.RegisterDriver("modbus", NewServer)
}

type RegisterBinding struct {
	ChannelID    string `json:"channel_id"`
	Target       string `json:"target"`        // "input" или "output" (по умолчанию "output")
	RegisterType string `json:"register_type"` // "holding" (по умолчанию) или "input"
	Address      uint16 `json:"address"`
	DataType     string `json:"data_type"`  // "uint16", "int16", "float32"
	Access       string `json:"access"`     // "ro", "rw", "wo"
	ByteOrder    string `json:"byte_order"` // опционально переопределяет byte_order сервера
}

type ServerConfig struct {
	Address   string            `json:"address"`
	UnitID    uint8             `json:"unit_id"`
	ByteOrder string            `json:"byte_order"` // "ABCD" (по умолчанию), "CDAB", "DCBA", "BADC"
	Bindings  []RegisterBinding `json:"bindings"`
}

type regSlot struct {
	channelIdx processimage.ChannelIndex
	isInput    bool
	dataType   string
	byteOrder  string
	wordOffset int
}

type Server struct {
	cfg           ServerConfig
	pi            *processimage.ProcessImage
	holdingRead   map[uint16]regSlot
	holdingWrite  map[uint16]regSlot
	inputRegsRead map[uint16]regSlot
}

func isValidByteOrder(bo string) bool {
	switch bo {
	case "ABCD", "CDAB", "DCBA", "BADC":
		return true
	default:
		return false
	}
}

func NewServer(rawCfg json.RawMessage, pi *processimage.ProcessImage) (transport.Driver, error) {
	var cfg ServerConfig
	dec := json.NewDecoder(bytes.NewReader(rawCfg))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("invalid modbus config: %w", err)
	}
	if cfg.Address == "" {
		return nil, fmt.Errorf("modbus address is required")
	}
	if cfg.UnitID == 0 {
		cfg.UnitID = 1
	}
	if cfg.ByteOrder == "" {
		cfg.ByteOrder = "ABCD"
	}
	if !isValidByteOrder(cfg.ByteOrder) {
		return nil, fmt.Errorf("unsupported modbus byte_order: %q", cfg.ByteOrder)
	}

	holdingRead := make(map[uint16]regSlot)
	holdingWrite := make(map[uint16]regSlot)
	inputRegsRead := make(map[uint16]regSlot)

	for _, b := range cfg.Bindings {
		idx, ok := pi.Resolve(b.ChannelID)
		if !ok {
			return nil, fmt.Errorf("modbus binding references unknown channel: %s", b.ChannelID)
		}

		target := b.Target
		if target == "" {
			target = "output"
		}
		if target != "input" && target != "output" {
			return nil, fmt.Errorf("modbus binding for %s: invalid target %q", b.ChannelID, b.Target)
		}

		regType := b.RegisterType
		if regType == "" {
			regType = "holding"
		}
		if regType != "holding" && regType != "input" {
			return nil, fmt.Errorf("modbus binding for %s: unsupported register_type %q", b.ChannelID, b.RegisterType)
		}

		bo := b.ByteOrder
		if bo == "" {
			bo = cfg.ByteOrder
		}
		if !isValidByteOrder(bo) {
			return nil, fmt.Errorf("modbus binding for %s: unsupported byte_order %q", b.ChannelID, bo)
		}

		if b.Access != "ro" && b.Access != "rw" && b.Access != "wo" {
			return nil, fmt.Errorf("modbus binding for %s: invalid access %q", b.ChannelID, b.Access)
		}
		if regType == "input" && b.Access != "ro" {
			return nil, fmt.Errorf("modbus binding for %s: input registers only support 'ro' access", b.ChannelID)
		}
		if (b.Access == "rw" || b.Access == "wo") && target != "input" {
			return nil, fmt.Errorf("modbus binding for %s: writable register must target 'input'", b.ChannelID)
		}

		regCount := uint16(1)
		switch b.DataType {
		case "uint16", "int16":
			regCount = 1
		case "float32":
			regCount = 2
		default:
			return nil, fmt.Errorf("modbus binding for %s: unsupported data_type %q", b.ChannelID, b.DataType)
		}

		canRead := b.Access == "ro" || b.Access == "rw"
		canWrite := b.Access == "rw" || b.Access == "wo"

		for offset := uint16(0); offset < regCount; offset++ {
			addr := b.Address + offset
			slot := regSlot{
				channelIdx: idx,
				isInput:    target == "input",
				dataType:   b.DataType,
				byteOrder:  bo,
				wordOffset: int(offset),
			}

			if regType == "input" {
				if _, dup := inputRegsRead[addr]; dup {
					return nil, fmt.Errorf("modbus input register collision at address %d", addr)
				}
				inputRegsRead[addr] = slot
				continue
			}

			if canRead {
				if _, dup := holdingRead[addr]; dup {
					return nil, fmt.Errorf("modbus holding readable register collision at address %d", addr)
				}
				holdingRead[addr] = slot
			}
			if canWrite {
				if _, dup := holdingWrite[addr]; dup {
					return nil, fmt.Errorf("modbus holding writable register collision at address %d", addr)
				}
				holdingWrite[addr] = slot
			}
		}
	}

	return &Server{
		cfg:           cfg,
		pi:            pi,
		holdingRead:   holdingRead,
		holdingWrite:  holdingWrite,
		inputRegsRead: inputRegsRead,
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	srv, err := modbus.NewServer(&modbus.ServerConfiguration{
		URL:        "tcp://" + s.cfg.Address,
		Timeout:    30 * time.Second,
		MaxClients: 10,
	}, s)
	if err != nil {
		return fmt.Errorf("create modbus server: %w", err)
	}

	if err := srv.Start(); err != nil {
		return fmt.Errorf("start modbus server: %w", err)
	}
	slog.Info("modbus tcp server listening", "address", s.cfg.Address, "unit_id", s.cfg.UnitID, "byte_order", s.cfg.ByteOrder)

	<-ctx.Done()
	slog.Info("stopping modbus tcp server")
	return srv.Stop()
}

func (s *Server) HandleHoldingRegisters(req *modbus.HoldingRegistersRequest) ([]uint16, error) {
	if req.UnitId != s.cfg.UnitID {
		return nil, modbus.ErrIllegalFunction
	}
	if req.IsWrite {
		return nil, s.handleWrite(req.Addr, req.Args)
	}
	return s.readFromMap(s.holdingRead, req.Addr, req.Quantity)
}

func (s *Server) HandleInputRegisters(req *modbus.InputRegistersRequest) ([]uint16, error) {
	if req.UnitId != s.cfg.UnitID {
		return nil, modbus.ErrIllegalFunction
	}
	return s.readFromMap(s.inputRegsRead, req.Addr, req.Quantity)
}

func (s *Server) readFromMap(slotMap map[uint16]regSlot, startAddr, quantity uint16) ([]uint16, error) {
	indices := make([]processimage.ChannelIndex, quantity)
	isInputs := make([]bool, quantity)
	matchedSlots := make([]regSlot, quantity)

	for i := uint16(0); i < quantity; i++ {
		slot, ok := slotMap[startAddr+i]
		if !ok {
			return nil, modbus.ErrIllegalDataAddress
		}
		indices[i] = slot.channelIdx
		isInputs[i] = slot.isInput
		matchedSlots[i] = slot
	}

	values := make([]float64, quantity)
	s.pi.ReadBatch(indices, isInputs, values)

	res := make([]uint16, quantity)
	for i, slot := range matchedSlots {
		val := values[i]
		switch slot.dataType {
		case "uint16":
			res[i] = swapBytes16(uint16(val), slot.byteOrder)
		case "int16":
			res[i] = swapBytes16(uint16(int16(val)), slot.byteOrder)
		case "float32":
			w0, w1 := encodeFloat32(float32(val), slot.byteOrder)
			if slot.wordOffset == 0 {
				res[i] = w0
			} else {
				res[i] = w1
			}
		}
	}

	return res, nil
}

func (s *Server) handleWrite(startAddr uint16, args []uint16) error {
	i := 0
	for i < len(args) {
		addr := startAddr + uint16(i)
		slot, ok := s.holdingWrite[addr]
		if !ok {
			return modbus.ErrIllegalDataAddress
		}

		switch slot.dataType {
		case "uint16":
			raw := swapBytes16(args[i], slot.byteOrder)
			s.pi.WriteInput(slot.channelIdx, float64(raw))
			i++

		case "int16":
			raw := swapBytes16(args[i], slot.byteOrder)
			s.pi.WriteInput(slot.channelIdx, float64(int16(raw)))
			i++

		case "float32":
			if slot.wordOffset != 0 || i+1 >= len(args) {
				return modbus.ErrIllegalDataValue
			}
			val := decodeFloat32(args[i], args[i+1], slot.byteOrder)
			s.pi.WriteInput(slot.channelIdx, float64(val))
			i += 2
		}
	}
	return nil
}

// --- Функции упаковки/распаковки с учетом порядка байт (ABCD, CDAB, DCBA, BADC) ---

func swapBytes16(v uint16, order string) uint16 {
	if order == "DCBA" || order == "BADC" {
		return (v >> 8) | (v << 8)
	}
	return v
}

func encodeFloat32(v float32, order string) (uint16, uint16) {
	bits := math.Float32bits(v)
	a := byte(bits >> 24)
	b := byte(bits >> 16)
	c := byte(bits >> 8)
	d := byte(bits)

	switch order {
	case "CDAB": // Word swap (ОВЕН, Modicon)
		return uint16(c)<<8 | uint16(d), uint16(a)<<8 | uint16(b)
	case "DCBA": // Full Little-Endian
		return uint16(d)<<8 | uint16(c), uint16(b)<<8 | uint16(a)
	case "BADC": // Byte swap inside words
		return uint16(b)<<8 | uint16(a), uint16(d)<<8 | uint16(c)
	default: // "ABCD" — Standard Big-Endian
		return uint16(a)<<8 | uint16(b), uint16(c)<<8 | uint16(d)
	}
}

func decodeFloat32(w0, w1 uint16, order string) float32 {
	b0, b1 := byte(w0>>8), byte(w0)
	b2, b3 := byte(w1>>8), byte(w1)

	var a, b, c, d byte
	switch order {
	case "CDAB":
		c, d, a, b = b0, b1, b2, b3
	case "DCBA":
		d, c, b, a = b0, b1, b2, b3
	case "BADC":
		b, a, d, c = b0, b1, b2, b3
	default: // "ABCD"
		a, b, c, d = b0, b1, b2, b3
	}

	bits := (uint32(a) << 24) | (uint32(b) << 16) | (uint32(c) << 8) | uint32(d)
	return math.Float32frombits(bits)
}

func (s *Server) HandleCoils(_ *modbus.CoilsRequest) ([]bool, error) {
	return nil, modbus.ErrIllegalFunction
}
func (s *Server) HandleDiscreteInputs(_ *modbus.DiscreteInputsRequest) ([]bool, error) {
	return nil, modbus.ErrIllegalFunction
}
