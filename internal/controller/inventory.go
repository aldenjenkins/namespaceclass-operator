/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	namespaceclassv1 "github.com/aldenjenkins/namespaceclass-operator/api/v1"
)

// inventoryEntry identifies an object this controller applied.
type inventoryEntry struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

func (e inventoryEntry) id() string {
	return e.APIVersion + "\x00" + e.Kind + "\x00" + e.Namespace + "\x00" + e.Name
}

func entryFromObject(obj *unstructured.Unstructured) inventoryEntry {
	return inventoryEntry{
		APIVersion: obj.GetAPIVersion(),
		Kind:       obj.GetKind(),
		Namespace:  obj.GetNamespace(),
		Name:       obj.GetName(),
	}
}

func entriesFromObjects(objs []*unstructured.Unstructured) []inventoryEntry {
	entries := make([]inventoryEntry, 0, len(objs))
	for _, obj := range objs {
		entries = append(entries, entryFromObject(obj))
	}
	return entries
}

func objectFromEntry(entry inventoryEntry) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetAPIVersion(entry.APIVersion)
	obj.SetKind(entry.Kind)
	obj.SetNamespace(entry.Namespace)
	obj.SetName(entry.Name)
	return obj
}

func readInventory(annotations map[string]string) ([]inventoryEntry, error) {
	raw := annotations[namespaceclassv1.InventoryAnnotation]
	if raw == "" {
		return nil, nil
	}
	var entries []inventoryEntry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("could not parse inventory: %w", err)
	}
	return entries, nil
}

func encodeInventory(entries []inventoryEntry) (string, error) {
	if len(entries) == 0 {
		return "", nil
	}
	sorted := make([]inventoryEntry, len(entries))
	copy(sorted, entries)
	slices.SortFunc(sorted, func(a, b inventoryEntry) int {
		return strings.Compare(a.id(), b.id())
	})
	data, err := json.Marshal(sorted)
	if err != nil {
		return "", fmt.Errorf("could not encode inventory: %w", err)
	}
	return string(data), nil
}
