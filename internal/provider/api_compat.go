package provider

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var (
	apiOnce     sync.Once
	apiCheckErr error
)

const (
	apiClientName    = "terraform"
	apiClientVersion = "0.9.1"
	apiGeneration    = "1"
)

type rawBytes struct{ b []byte }

type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error) {
	msg, ok := v.(*rawBytes)
	if !ok {
		return nil, fmt.Errorf("raw codec: %T", v)
	}
	return msg.b, nil
}

func (rawCodec) Unmarshal(data []byte, v any) error {
	msg, ok := v.(*rawBytes)
	if !ok {
		return fmt.Errorf("raw codec: %T", v)
	}
	msg.b = append([]byte(nil), data...)
	return nil
}

func (rawCodec) Name() string { return "kcore-raw" }

func apiMetadata(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx,
		"kcore-client-name", apiClientName,
		"kcore-client-version", apiClientVersion,
		"kcore-api-generation", apiGeneration,
	)
}

type skipAPICheck struct{}

// apiInterceptor stamps the compatibility contract on every call and, once,
// refuses a controller whose generation is not 1 or that lacks feature core.
// A controller that does not implement GetApiInfo yet is accepted.
func apiInterceptor(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	ctx = apiMetadata(ctx)
	if ctx.Value(skipAPICheck{}) == nil && !strings.HasSuffix(method, "/GetApiInfo") && !strings.Contains(method, "grpc.health.v1.Health") {
		apiOnce.Do(func() {
			apiCheckErr = checkAPIInfo(context.WithValue(ctx, skipAPICheck{}, true), cc)
		})
		if apiCheckErr != nil {
			return apiCheckErr
		}
	}
	return invoker(ctx, method, req, reply, cc, opts...)
}

func checkAPIInfo(ctx context.Context, cc *grpc.ClientConn) error {
	var out rawBytes
	err := cc.Invoke(ctx, "/kcore.controller.Controller/GetApiInfo", &rawBytes{}, &out, grpc.ForceCodec(rawCodec{}))
	if err != nil {
		switch status.Code(err) {
		case codes.Unimplemented, codes.Unavailable, codes.DeadlineExceeded:
			return nil
		default:
			return err
		}
	}
	_, generation, features := parseAPIInfo(out.b)
	if generation != 0 && generation != 1 {
		return fmt.Errorf("controller API generation %d; this provider speaks generation 1", generation)
	}
	if len(features) == 0 {
		return nil
	}
	for _, feature := range features {
		if feature == "core" {
			return nil
		}
	}
	return fmt.Errorf("controller does not advertise feature core")
}

// parseAPIInfo reads product_version (1), api_generation (2), and feature ids
// nested in ApiFeature messages on field 5.
func parseAPIInfo(buf []byte) (version string, generation uint64, features []string) {
	i := 0
	for i < len(buf) {
		key, n := binary.Uvarint(buf[i:])
		if n <= 0 {
			return
		}
		i += n
		tag := key >> 3
		wire := key & 7
		switch wire {
		case 0:
			v, m := binary.Uvarint(buf[i:])
			if m <= 0 {
				return
			}
			i += m
			if tag == 2 {
				generation = v
			}
		case 2:
			ln, m := binary.Uvarint(buf[i:])
			if m <= 0 {
				return
			}
			i += m
			if i+int(ln) > len(buf) {
				return
			}
			payload := buf[i : i+int(ln)]
			i += int(ln)
			switch tag {
			case 1:
				version = string(payload)
			case 5:
				if id := protoStringField(payload, 1); id != "" {
					features = append(features, id)
				}
			}
		default:
			return
		}
	}
	return
}

func protoStringField(buf []byte, want uint64) string {
	i := 0
	for i < len(buf) {
		key, n := binary.Uvarint(buf[i:])
		if n <= 0 {
			return ""
		}
		i += n
		tag := key >> 3
		wire := key & 7
		switch wire {
		case 0:
			_, m := binary.Uvarint(buf[i:])
			if m <= 0 {
				return ""
			}
			i += m
		case 2:
			ln, m := binary.Uvarint(buf[i:])
			if m <= 0 || i+m+int(ln) > len(buf) {
				return ""
			}
			i += m
			payload := buf[i : i+int(ln)]
			i += int(ln)
			if tag == want {
				return string(payload)
			}
		default:
			return ""
		}
	}
	return ""
}
