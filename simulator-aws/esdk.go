package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"

	"golang.org/x/crypto/hkdf"
)

// An AWS Encryption SDK message (esdk-message-format.md.gz) in message format
// version 1 under algorithm suite 01 78: AES-256-GCM with a data key derived
// by HKDF-SHA-256, no signature and no key commitment (esdk-algorithms-reference.md.gz),
// its body in frames of 4096 bytes with the deterministic IVs of
// esdk-iv-reference.md.gz and the body AAD of esdk-body-aad-reference.md.gz.

const (
	esdkVersion1       = 0x01
	esdkTypeCustomer   = 0x80
	esdkAlgorithm      = 0x0178
	esdkContentFramed  = 0x02
	esdkIVLength       = 12
	esdkTagLength      = 16
	esdkFrameLength    = 4096
	esdkMessageIDBytes = 16
	esdkDataKeyBytes   = 32
	esdkFinalFrame     = 0xFFFFFFFF

	esdkFrameAAD      = "AWSKMSEncryptionClient Frame"
	esdkFinalFrameAAD = "AWSKMSEncryptionClient Final Frame"

	// esdkKMSProvider is the key provider ID of an encrypted data key AWS KMS
	// wrapped; its provider information is the KMS key's ARN.
	esdkKMSProvider = "aws-kms"
)

var errESDKMessage = errors.New("not a valid AWS Encryption SDK message")

// esdkDataKey is one encrypted data key of a message header.
type esdkDataKey struct {
	ProviderID   string
	ProviderInfo string
	Ciphertext   []byte
}

// esdkSerializeContext encodes an encryption context as the header's AAD:
// pairs sorted by key, each length-prefixed.
func esdkSerializeContext(context map[string]string) []byte {
	if len(context) == 0 {
		return nil
	}
	keys := make([]string, 0, len(context))
	for k := range context {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint16(len(keys)))
	for _, k := range keys {
		esdkPutField(&b, []byte(k))
		esdkPutField(&b, []byte(context[k]))
	}
	return b.Bytes()
}

func esdkPutField(b *bytes.Buffer, field []byte) {
	_ = binary.Write(b, binary.BigEndian, uint16(len(field)))
	b.Write(field)
}

func esdkDeriveKey(dataKey, messageID []byte) (cipher.AEAD, error) {
	info := make([]byte, 2, 2+len(messageID))
	binary.BigEndian.PutUint16(info, esdkAlgorithm)
	info = append(info, messageID...)
	key := make([]byte, esdkDataKeyBytes)
	if _, err := io.ReadFull(hkdf.New(sha256.New, dataKey, nil, info), key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func esdkIV(sequence uint32) []byte {
	iv := make([]byte, esdkIVLength)
	binary.BigEndian.PutUint32(iv[8:], sequence)
	return iv
}

func esdkBodyAAD(messageID []byte, label string, sequence uint32, contentLength int) []byte {
	aad := append(append([]byte{}, messageID...), label...)
	aad = binary.BigEndian.AppendUint32(aad, sequence)
	return binary.BigEndian.AppendUint64(aad, uint64(contentLength))
}

// esdkEncrypt seals plaintext under dataKey, recording the encrypted data key
// and the encryption context in the header.
func esdkEncrypt(plaintext []byte, context map[string]string, dataKey []byte, edk esdkDataKey) ([]byte, error) {
	messageID := make([]byte, esdkMessageIDBytes)
	if _, err := rand.Read(messageID); err != nil {
		return nil, err
	}
	aead, err := esdkDeriveKey(dataKey, messageID)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.Write([]byte{esdkVersion1, esdkTypeCustomer})
	_ = binary.Write(&b, binary.BigEndian, uint16(esdkAlgorithm))
	b.Write(messageID)
	esdkPutField(&b, esdkSerializeContext(context))
	_ = binary.Write(&b, binary.BigEndian, uint16(1))
	esdkPutField(&b, []byte(edk.ProviderID))
	esdkPutField(&b, []byte(edk.ProviderInfo))
	esdkPutField(&b, edk.Ciphertext)
	b.WriteByte(esdkContentFramed)
	b.Write([]byte{0, 0, 0, 0})
	b.WriteByte(esdkIVLength)
	_ = binary.Write(&b, binary.BigEndian, uint32(esdkFrameLength))
	headerIV := esdkIV(0)
	tag := aead.Seal(nil, headerIV, nil, b.Bytes())
	b.Write(headerIV)
	b.Write(tag)

	sequence := uint32(1)
	for ; len(plaintext) >= esdkFrameLength; sequence++ {
		frame := plaintext[:esdkFrameLength]
		plaintext = plaintext[esdkFrameLength:]
		iv := esdkIV(sequence)
		_ = binary.Write(&b, binary.BigEndian, sequence)
		b.Write(iv)
		b.Write(aead.Seal(nil, iv, frame, esdkBodyAAD(messageID, esdkFrameAAD, sequence, len(frame))))
	}
	iv := esdkIV(sequence)
	_ = binary.Write(&b, binary.BigEndian, uint32(esdkFinalFrame))
	_ = binary.Write(&b, binary.BigEndian, sequence)
	b.Write(iv)
	_ = binary.Write(&b, binary.BigEndian, uint32(len(plaintext)))
	b.Write(aead.Seal(nil, iv, plaintext, esdkBodyAAD(messageID, esdkFinalFrameAAD, sequence, len(plaintext))))
	return b.Bytes(), nil
}

type esdkReader struct {
	data []byte
	err  error
}

func (r *esdkReader) take(n int) []byte {
	if r.err != nil || n > len(r.data) {
		r.err = errESDKMessage
		return nil
	}
	out := r.data[:n]
	r.data = r.data[n:]
	return out
}

func (r *esdkReader) u8() byte {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *esdkReader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.BigEndian.Uint16(b)
	}
	return 0
}

func (r *esdkReader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}

func (r *esdkReader) field() []byte { return r.take(int(r.u16())) }

// esdkMessage is a parsed message whose body is still sealed.
type esdkMessage struct {
	MessageID []byte
	Context   map[string]string
	DataKeys  []esdkDataKey
	header    []byte
	headerTag []byte
	body      []byte
}

// esdkParse reads the header of a message this codec writes.
func esdkParse(message []byte) (esdkMessage, error) {
	r := &esdkReader{data: message}
	if r.u8() != esdkVersion1 || r.u8() != esdkTypeCustomer || r.u16() != esdkAlgorithm {
		return esdkMessage{}, errESDKMessage
	}
	m := esdkMessage{MessageID: r.take(esdkMessageIDBytes), Context: map[string]string{}}
	if aad := r.field(); len(aad) > 0 {
		ar := &esdkReader{data: aad}
		for n := ar.u16(); n > 0 && ar.err == nil; n-- {
			k := ar.field()
			m.Context[string(k)] = string(ar.field())
		}
		if ar.err != nil || len(ar.data) > 0 {
			return esdkMessage{}, errESDKMessage
		}
	}
	for n := r.u16(); n > 0 && r.err == nil; n-- {
		m.DataKeys = append(m.DataKeys, esdkDataKey{ProviderID: string(r.field()), ProviderInfo: string(r.field()), Ciphertext: r.field()})
	}
	contentType, reserved, ivLength, frameLength := r.u8(), r.u32(), r.u8(), r.u32()
	if r.err != nil || contentType != esdkContentFramed || reserved != 0 || ivLength != esdkIVLength || frameLength != esdkFrameLength {
		return esdkMessage{}, errESDKMessage
	}
	m.header = message[:len(message)-len(r.data)]
	if iv := r.take(esdkIVLength); !bytes.Equal(iv, esdkIV(0)) {
		return esdkMessage{}, errESDKMessage
	}
	m.headerTag = r.take(esdkTagLength)
	m.body = r.data
	return m, r.err
}

// esdkDecrypt opens a parsed message with its plaintext data key.
func esdkDecrypt(m esdkMessage, dataKey []byte) ([]byte, error) {
	aead, err := esdkDeriveKey(dataKey, m.MessageID)
	if err != nil {
		return nil, err
	}
	if _, err := aead.Open(nil, esdkIV(0), m.headerTag, m.header); err != nil {
		return nil, fmt.Errorf("header authentication: %w", err)
	}
	r := &esdkReader{data: m.body}
	var plaintext []byte
	for want := uint32(1); ; want++ {
		final := false
		sequence := r.u32()
		if sequence == esdkFinalFrame {
			final, sequence = true, r.u32()
		}
		if r.err != nil || sequence != want {
			return nil, errESDKMessage
		}
		if iv := r.take(esdkIVLength); !bytes.Equal(iv, esdkIV(sequence)) {
			return nil, errESDKMessage
		}
		length, label := esdkFrameLength, esdkFrameAAD
		if final {
			length, label = int(r.u32()), esdkFinalFrameAAD
		}
		sealed := r.take(length + esdkTagLength)
		if r.err != nil {
			return nil, r.err
		}
		frame, err := aead.Open(nil, esdkIV(sequence), sealed, esdkBodyAAD(m.MessageID, label, sequence, length))
		if err != nil {
			return nil, fmt.Errorf("frame %d: %w", sequence, err)
		}
		plaintext = append(plaintext, frame...)
		if final {
			if len(r.data) > 0 {
				return nil, errESDKMessage
			}
			return plaintext, nil
		}
	}
}
