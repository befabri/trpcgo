// The json/v2 API needs the go1.27 language version in a go1.26 module.

//go:build goexperiment.jsonv2 && go1.27

package methods

import "encoding/json/jsontext"

func init() {
	Values = append(Values, StreamValue{}, StreamPointer{}, StreamsAndText{}, EmbedsStream{}, StreamsAlias{}, StreamsByValue{}, StreamsWrongWay{})
}

type StreamValue struct{ N int }

func (StreamValue) MarshalJSONTo(e *jsontext.Encoder) error      { return e.WriteToken(jsontext.True) }
func (*StreamValue) UnmarshalJSONFrom(d *jsontext.Decoder) error { return d.SkipValue() }

type StreamPointer struct{ N int }

func (*StreamPointer) MarshalJSONTo(e *jsontext.Encoder) error     { return e.WriteToken(jsontext.True) }
func (*StreamPointer) UnmarshalJSONFrom(d *jsontext.Decoder) error { return d.SkipValue() }

type StreamsAndText struct {
	StreamValue
	TextValue
}

type EmbedsStream struct{ *StreamPointer }

type encoder = jsontext.Encoder

type StreamsAlias struct{ N int }

func (StreamsAlias) MarshalJSONTo(e *encoder) error { return e.WriteToken(jsontext.True) }

type StreamsByValue struct{ N int }

func (StreamsByValue) MarshalJSONTo(jsontext.Encoder) error { return nil }

type StreamsWrongWay struct{ N int }

func (*StreamsWrongWay) UnmarshalJSONFrom(*jsontext.Encoder) error { return nil }
